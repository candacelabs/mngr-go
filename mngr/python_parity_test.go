//go:build linux

package mngr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

type pythonFixture struct {
	executable string
	dir        string
	env        []string
}

func newPythonFixture(t *testing.T) pythonFixture {
	t.Helper()
	executable := os.Getenv("MNGR_PYTHON_PARITY_BIN")
	if executable == "" {
		t.Skip("set MNGR_PYTHON_PARITY_BIN to an installed Python mngr")
	}
	root, err := os.MkdirTemp("", "mngr-parity-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	for _, dir := range []string{"state", "config", "tmux", "work"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(root, "config", "settings.local.toml")
	if err := os.WriteFile(config, []byte("[providers.modal]\nis_enabled = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := slices.DeleteFunc(os.Environ(), func(value string) bool {
		return strings.HasPrefix(value, "TMUX=") || strings.HasPrefix(value, "TMUX_PANE=")
	})
	fixture := pythonFixture{
		executable: executable,
		dir:        filepath.Join(root, "work"),
		env: append(env, "MNGR_HOST_DIR="+filepath.Join(root, "state"),
			"MNGR_PROJECT_CONFIG_DIR="+filepath.Dir(config), "MNGR_ROOT_NAME=mngr",
			"MNGR_PREFIX=contract-test-", "MNGR_HEADLESS=1", "TMUX_TMPDIR="+filepath.Join(root, "tmux")),
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = fixture.command(ctx, "tmux", "kill-server").Run()
	})
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null", "-c", "user.name=Contract Fixture",
			"-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "fixture"},
	} {
		if out, err := fixture.command(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	return fixture
}

func (fixture pythonFixture) command(ctx context.Context, executable string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, executable, args...)
	command.Dir = fixture.dir
	command.Env = fixture.env
	return command
}

func (fixture pythonFixture) invoke(t *testing.T, expected int32, operation mngrv1.PythonCommand, args ...string) *mngrv1.PythonResult {
	t.Helper()
	invocation := &mngrv1.PythonInvocation{Command: operation, Argv: args, TimeoutSeconds: 45}
	if _, err := mngrv1.RefinePythonInvocation(invocation); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(invocation.GetTimeoutSeconds())*time.Second)
	defer cancel()
	name := strings.ToLower(strings.TrimPrefix(invocation.GetCommand().String(), "PYTHON_COMMAND_"))
	command := fixture.command(ctx, fixture.executable, append([]string{name}, invocation.GetArgv()...)...)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("Python mngr %s: %v", name, err)
		}
	}
	result := &mngrv1.PythonResult{CliExitCode: int32(command.ProcessState.ExitCode()), Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if _, err := mngrv1.RefinePythonResult(result); err != nil {
		t.Fatal(err)
	}
	if result.GetCliExitCode() != expected {
		t.Fatalf("Python mngr %s exit %d, wanted %d: %s", name, result.GetCliExitCode(), expected, stderr.Bytes())
	}
	return result
}

func TestPythonCommandLifecycleParity(t *testing.T) {
	python := newPythonFixture(t)
	goManager := localTestService(t)
	ctx := t.Context()
	name := "contract-fixture"
	request := &mngrv1.CreateRequest{Name: name, AgentType: "command", Workspace: python.dir, Command: []string{"sleep", "150"}}
	goAgent, err := goManager.Create(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	createArgs := []string{name, "--type", "command", "--no-connect", "--no-ensure-clean", "--format", "json", "--", "sleep", "150"}
	pythonCreated := python.invoke(t, 0, mngrv1.PythonCommand_PYTHON_COMMAND_CREATE, createArgs...)
	var pythonAgent struct {
		ID string `json:"agent_id"`
	}
	if err := json.Unmarshal(pythonCreated.GetStdout(), &pythonAgent); err != nil || pythonAgent.ID == "" {
		t.Fatalf("Python create did not return an agent ID: %s, %v", pythonCreated.GetStdout(), err)
	}
	compareAgentLists(t, python, goManager)
	python.invoke(t, 1, mngrv1.PythonCommand_PYTHON_COMMAND_CREATE, createArgs...)
	if _, err := goManager.Create(ctx, request); !errors.Is(err, ErrConflict) {
		t.Fatalf("Go create accepted duplicate: %v", err)
	}
	pythonReuse := python.invoke(t, 0, mngrv1.PythonCommand_PYTHON_COMMAND_CREATE, append([]string{"--reuse"}, createArgs...)...)
	var reused struct {
		ID string `json:"agent_id"`
	}
	if err := json.Unmarshal(pythonReuse.GetStdout(), &reused); err != nil || reused.ID != pythonAgent.ID {
		t.Fatalf("Python reuse changed identity: %s, %v", pythonReuse.GetStdout(), err)
	}
	goReuse, err := goManager.Create(ctx, &mngrv1.CreateRequest{Name: name, Reuse: true})
	if err != nil || goReuse.GetId() != goAgent.GetId() {
		t.Fatalf("Go reuse changed identity: %v, %v", goReuse, err)
	}
	goID := goAgent.GetId()
	command := "printf '%s' 'mngr contract output'"
	goExec, err := goManager.Exec(ctx, &mngrv1.ExecRequest{Id: goID, ShellCommand: command})
	pythonExec := python.invoke(t, 0, mngrv1.PythonCommand_PYTHON_COMMAND_EXEC, name, command)
	if err != nil || len(goExec.GetStdout()) == 0 || !bytes.HasPrefix(pythonExec.GetStdout(), goExec.GetStdout()) {
		t.Fatalf("successful command output differs: Go %v (%v), Python %q", goExec, err, pythonExec.GetStdout())
	}
	python.invoke(t, 1, mngrv1.PythonCommand_PYTHON_COMMAND_EXEC, name, "exit 23")
	failed, err := goManager.Exec(ctx, &mngrv1.ExecRequest{Id: goID, ShellCommand: "exit 23"})
	if err != nil || failed.GetExitCode() != 23 {
		t.Fatalf("Go should return the subprocess status: %v, %v", failed, err)
	}
	python.invoke(t, 0, mngrv1.PythonCommand_PYTHON_COMMAND_STOP, name, "--format", "json")
	if _, err := goManager.Stop(ctx, &mngrv1.StopRequest{Id: goID}); err != nil {
		t.Fatal(err)
	}
	compareAgentLists(t, python, goManager)
	python.invoke(t, 0, mngrv1.PythonCommand_PYTHON_COMMAND_START, name, "--no-connect", "--no-resume", "--format", "json")
	if _, err := goManager.Start(ctx, &mngrv1.StartRequest{Id: goID}); err != nil {
		t.Fatal(err)
	}
	compareAgentLists(t, python, goManager)
	python.invoke(t, 0, mngrv1.PythonCommand_PYTHON_COMMAND_DESTROY, name, "--force", "--format", "json")
	if _, err := goManager.Destroy(ctx, &mngrv1.DestroyRequest{Id: goID, Force: true}); err != nil {
		t.Fatal(err)
	}
	compareAgentLists(t, python, goManager)
	python.invoke(t, 1, mngrv1.PythonCommand_PYTHON_COMMAND_STOP, name)
	if _, err := goManager.Stop(ctx, &mngrv1.StopRequest{Id: goID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Go stop after destroy: %v", err)
	}
}

func compareAgentLists(t *testing.T, python pythonFixture, manager *Service) {
	t.Helper()
	var result struct {
		Agents []struct {
			Name  string `json:"name"`
			State string `json:"state"`
			Type  string `json:"type"`
		} `json:"agents"`
	}
	observed := python.invoke(t, 0, mngrv1.PythonCommand_PYTHON_COMMAND_LIST, "--provider", "local", "--format", "json")
	if err := json.Unmarshal(observed.GetStdout(), &result); err != nil {
		t.Fatal(err)
	}
	agents, err := manager.List(t.Context(), &mngrv1.ListRequest{Provider: "local"})
	if err != nil || len(agents.GetAgents()) != len(result.Agents) {
		t.Fatalf("list membership differs: Go %v (%v), Python %v", agents, err, result.Agents)
	}
	for index, agent := range agents.GetAgents() {
		expected := result.Agents[index]
		state := strings.TrimPrefix(agent.GetState().String(), "AGENT_STATE_")
		if agent.GetName() != expected.Name || state != expected.State || agent.GetAgentType() != expected.Type {
			t.Fatalf("agent differs: Go %v, Python %v", agent, expected)
		}
	}
}
