package mngr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

const maxExecOutput = 1024 * 1024

type processOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (output *processOutput) Write(part []byte) (int, error) {
	retain := min(len(part), maxExecOutput-output.buffer.Len())
	if retain < len(part) {
		output.truncated = true
	}
	_, _ = output.buffer.Write(part[:retain])
	return len(part), nil
}

func (provider *LocalProvider) Exec(ctx context.Context, request *mngrv1.ExecRequest) (*mngrv1.ExecResponse, error) {
	provider.mu.Lock()
	agent, err := provider.find(ctx, request.GetId())
	if err != nil {
		provider.mu.Unlock()
		return nil, err
	}
	workspace := agent.workspace
	env := agent.env
	provider.mu.Unlock()
	if request.GetWorkspace() != "" {
		workspace = request.GetWorkspace()
	}
	return execute(ctx, workspace, env, request)
}

func execute(ctx context.Context, workspace string, env []string, request *mngrv1.ExecRequest) (*mngrv1.ExecResponse, error) {
	if request.GetTimeoutSeconds() != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(request.GetTimeoutSeconds())*time.Second)
		defer cancel()
	}
	args := request.GetArgv()
	if request.GetShellCommand() != "" {
		args = []string{"sh", "-c", request.GetShellCommand()}
	}
	if len(args) == 0 || args[0] == "" {
		return nil, fmt.Errorf("%w: executable required", ErrInvalid)
	}
	command := exec.CommandContext(ctx, args[0], args[1:]...)
	command.Dir, command.Env = workspace, env
	var stdout, stderr processOutput
	command.Stdout, command.Stderr = &stdout, &stderr
	setProcessGroup(command)
	group := &processGroup{command: command}
	command.Cancel = group.stop
	// A descendant that retained an output fd must not hang Wait indefinitely.
	command.WaitDelay = time.Second
	err := command.Start()
	if err == nil {
		err = group.wait()
	}
	result := &mngrv1.ExecResponse{
		ExitCode:        -1,
		Stdout:          stdout.buffer.Bytes(),
		Stderr:          stderr.buffer.Bytes(),
		StdoutTruncated: stdout.truncated,
		StderrTruncated: stderr.truncated,
	}
	if command.ProcessState != nil {
		result.ExitCode = int32(command.ProcessState.ExitCode())
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return result, nil
	}
	return result, err
}

type processGroup struct {
	command *exec.Cmd
	mu      sync.Mutex
	ended   bool
}

func (group *processGroup) stop() error {
	group.mu.Lock()
	defer group.mu.Unlock()
	if group.ended {
		return nil
	}
	return killProcessGroup(group.command)
}

func (group *processGroup) wait() error {
	// On Linux the leader pins its PID and process group until Wait reaps it.
	// Stop and the reaper share this lock so a recycled numeric PID cannot
	// receive the group signal after that point.
	exited := awaitGroupLeader(group.command)
	group.mu.Lock()
	var cleanup error
	if exited {
		cleanup = killProcessGroup(group.command)
		group.ended = true
	}
	group.mu.Unlock()
	result := group.command.Wait()
	group.mu.Lock()
	group.ended = true
	group.mu.Unlock()
	return errors.Join(result, cleanup)
}

// Close stops and reaps the local agents' process groups. It may be retried
// when the caller's context expires. Close the consuming Service first to
// cancel its outstanding Exec requests.
func (provider *LocalProvider) Close(ctx context.Context) error {
	provider.mu.Lock()
	provider.closed = true
	var processes []*localProcess
	var issues []error
	for _, agent := range provider.agents {
		if agent.process == nil {
			continue
		}
		if err := stopProcess(agent.process); err != nil {
			issues = append(issues, err)
			continue
		}
		processes = append(processes, agent.process)
	}
	provider.mu.Unlock()
	for _, process := range processes {
		if err := waitProcess(ctx, process); err != nil {
			return errors.Join(append(issues, err)...)
		}
	}
	return errors.Join(issues...)
}
