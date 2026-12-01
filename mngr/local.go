package mngr

import (
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

// LocalProvider manages command agents on the current host. It owns child
// processes and their waiters. It uses the host's filesystem and permissions.
type LocalProvider struct {
	mu     sync.Mutex
	closed bool
	agents map[string]*localAgent
	names  map[string]string
}

type localAgent struct {
	id         string
	name       string
	workspace  string
	command    []string
	env        []string
	labels     map[string]string
	state      mngrv1.AgentState
	process    *localProcess
	destroying bool
}

type localProcess struct {
	group   *processGroup
	done    chan struct{}
	stopped bool
}

// NewLocalProvider makes an independent local agent namespace.
func NewLocalProvider() *LocalProvider {
	return &LocalProvider{
		agents: make(map[string]*localAgent),
		names:  make(map[string]string),
	}
}

func (*LocalProvider) Name() string { return "local" }

func (provider *LocalProvider) Create(ctx context.Context, request *mngrv1.CreateRequest) (*mngrv1.Agent, error) {
	if kind := request.GetAgentType(); kind != "" && kind != "command" {
		return nil, fmt.Errorf("%w: local agent type %q", ErrUnsupported, kind)
	}
	if (request.GetHost() != "" && request.GetHost() != "local") || request.GetNewHost() {
		return nil, fmt.Errorf("%w: local provider uses the current host", ErrUnsupported)
	}
	workspace := request.GetWorkspace()
	if workspace == "" {
		var err error
		workspace, err = os.Getwd()
		if err != nil {
			return nil, err
		}
	}
	random := strings.ToLower(rand.Text())
	name := request.GetName()
	if name == "" {
		name = "agent-" + random[:8]
	}
	agent := &localAgent{
		id:        "agent-" + random,
		name:      name,
		workspace: workspace,
		command:   slices.Clone(request.GetCommand()),
		env:       requestEnv(request.GetEnv()),
		labels:    maps.Clone(request.GetLabels()),
	}
	return provider.create(ctx, agent, request.GetReuse())
}

func (provider *LocalProvider) create(ctx context.Context, agent *localAgent, reuse bool) (*mngrv1.Agent, error) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if err := provider.ready(ctx); err != nil {
		return nil, err
	}
	if id := provider.names[agent.name]; id != "" {
		existing := provider.agents[id]
		if reuse && !existing.destroying {
			return existing.info(), nil
		}
		return nil, fmt.Errorf("%w: %s", ErrConflict, agent.name)
	}
	if len(agent.command) == 0 || agent.command[0] == "" {
		return nil, fmt.Errorf("%w: local command required", ErrInvalid)
	}
	if err := provider.startLocked(agent); err != nil {
		return nil, err
	}
	provider.agents[agent.id] = agent
	provider.names[agent.name] = agent.id
	return agent.info(), nil
}

func (provider *LocalProvider) List(ctx context.Context, _ *mngrv1.ListRequest) (*mngrv1.ListResponse, error) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if err := provider.ready(ctx); err != nil {
		return nil, err
	}
	response := &mngrv1.ListResponse{Agents: make([]*mngrv1.Agent, 0, len(provider.agents))}
	for _, name := range slices.Sorted(maps.Keys(provider.names)) {
		response.Agents = append(response.Agents, provider.agents[provider.names[name]].info())
	}
	return response, nil
}

func (provider *LocalProvider) Inspect(ctx context.Context, request *mngrv1.InspectRequest) (*mngrv1.Agent, error) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	agent, err := provider.find(ctx, request.GetId())
	if err != nil {
		return nil, err
	}
	return agent.info(), nil
}

func (provider *LocalProvider) Start(ctx context.Context, request *mngrv1.StartRequest) (*mngrv1.Agent, error) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	agent, err := provider.find(ctx, request.GetId())
	if err != nil {
		return nil, err
	}
	if agent.destroying || (agent.process != nil && agent.process.stopped) {
		return nil, fmt.Errorf("%w: %s is stopping", ErrConflict, agent.name)
	}
	if agent.process == nil {
		if err := provider.startLocked(agent); err != nil {
			return nil, err
		}
	}
	return agent.info(), nil
}

func (provider *LocalProvider) startLocked(agent *localAgent) error {
	command := exec.Command(agent.command[0], agent.command[1:]...)
	command.Dir = agent.workspace
	command.Env = agent.env
	setProcessGroup(command)
	if err := command.Start(); err != nil {
		return err
	}
	process := &localProcess{group: &processGroup{command: command}, done: make(chan struct{})}
	agent.process = process
	agent.state = mngrv1.AgentState_AGENT_STATE_WAITING
	go provider.wait(agent, process)
	return nil
}

func (provider *LocalProvider) wait(agent *localAgent, process *localProcess) {
	err := process.group.wait()
	provider.mu.Lock()
	defer provider.mu.Unlock()
	agent.process = nil
	switch {
	case process.stopped:
		agent.state = mngrv1.AgentState_AGENT_STATE_STOPPED
	case err != nil:
		agent.state = mngrv1.AgentState_AGENT_STATE_FAILED
	default:
		agent.state = mngrv1.AgentState_AGENT_STATE_DONE
	}
	close(process.done)
}

func (provider *LocalProvider) Stop(ctx context.Context, request *mngrv1.StopRequest) (*mngrv1.Agent, error) {
	agent, process, err := provider.requestStop(ctx, request.GetId(), false, true)
	if err != nil {
		return nil, err
	}
	if err := waitProcess(ctx, process); err != nil {
		return nil, err
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	return agent.info(), nil
}

func (provider *LocalProvider) Destroy(ctx context.Context, request *mngrv1.DestroyRequest) (*mngrv1.Agent, error) {
	agent, process, err := provider.requestStop(ctx, request.GetId(), true, request.GetForce())
	if err != nil {
		return nil, err
	}
	if err := waitProcess(ctx, process); err != nil {
		return nil, err
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if provider.agents[agent.id] == agent {
		delete(provider.agents, agent.id)
		delete(provider.names, agent.name)
	}
	agent.state = mngrv1.AgentState_AGENT_STATE_DESTROYED
	return agent.info(), nil
}

func (provider *LocalProvider) requestStop(ctx context.Context, id string, destroy, force bool) (*localAgent, *localProcess, error) {
	provider.mu.Lock()
	defer provider.mu.Unlock()
	agent, err := provider.find(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	process := agent.process
	if destroy && process != nil && !force && !agent.destroying {
		return nil, nil, fmt.Errorf("%w: stop %s before destroying it or set force", ErrConflict, agent.name)
	}
	if process != nil {
		if err := stopProcess(process); err != nil {
			return nil, nil, err
		}
	} else {
		agent.state = mngrv1.AgentState_AGENT_STATE_STOPPED
	}
	agent.destroying = agent.destroying || destroy
	return agent, process, nil
}

func stopProcess(process *localProcess) error {
	if !process.stopped {
		if err := process.group.stop(); err != nil {
			return err
		}
		process.stopped = true
	}
	return nil
}

func waitProcess(ctx context.Context, process *localProcess) error {
	if process == nil {
		return nil
	}
	select {
	case <-process.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (provider *LocalProvider) ready(ctx context.Context) error {
	if provider.closed {
		return ErrClosed
	}
	return ctx.Err()
}

func (provider *LocalProvider) find(ctx context.Context, id string) (*localAgent, error) {
	if err := provider.ready(ctx); err != nil {
		return nil, err
	}
	agent := provider.agents[id]
	if agent == nil {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return agent, nil
}

func (agent *localAgent) info() *mngrv1.Agent {
	info := &mngrv1.Agent{
		Id:        agent.id,
		Name:      agent.name,
		Provider:  "local",
		AgentType: "command",
		State:     agent.state,
		Workspace: agent.workspace,
		Host:      "local",
		Labels:    maps.Clone(agent.labels),
	}
	if agent.process != nil {
		info.Pid = int32(agent.process.group.command.Process.Pid)
	}
	return info
}

func requestEnv(overrides map[string]string) []string {
	values := os.Environ()
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		values = append(values, name+"="+overrides[name])
	}
	return values
}
