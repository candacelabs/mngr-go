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
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"
)

//go:generate go tool mockgen -source=python_parity_test.go -aux_files=mngr=service.go -destination=python_parity_mock_test.go -package=mngr -build_constraint=linux -mock_names=parityProvider=MockParityProvider

type parityProvider interface {
	Provider
	Creator
	Lister
	Starter
	Stopper
	Destroyer
	Executor
}

type pythonFixture struct {
	executable string
	dir        string
	env        []string
}

func newPythonFixture(ctx ginkgo.SpecContext) pythonFixture {
	ginkgo.GinkgoHelper()
	executable := os.Getenv("MNGR_PYTHON_PARITY_BIN")
	if executable == "" {
		ginkgo.Skip("set MNGR_PYTHON_PARITY_BIN to an installed Python mngr")
	}
	root := ginkgo.GinkgoT().TempDir()
	for _, dir := range []string{"state", "config", "tmux", "work"} {
		gomega.Expect(os.Mkdir(filepath.Join(root, dir), 0o700)).To(gomega.Succeed())
	}
	config := filepath.Join(root, "config", "settings.local.toml")
	gomega.Expect(os.WriteFile(config, []byte("[providers.modal]\nis_enabled = false\n"), 0o600)).To(gomega.Succeed())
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
	ginkgo.DeferCleanup(func(ctx ginkgo.SpecContext) {
		_ = fixture.command(ctx, "tmux", "kill-server").Run()
	}, ginkgo.NodeTimeout(5*time.Second))
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null", "-c", "user.name=Contract Fixture",
			"-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "fixture"},
	} {
		out, err := fixture.command(ctx, "git", args...).CombinedOutput()
		gomega.Expect(err).NotTo(gomega.HaveOccurred(), "git %v: %s", args, out)
	}
	return fixture
}

func (fixture pythonFixture) command(ctx context.Context, executable string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, executable, args...)
	command.Dir = fixture.dir
	command.Env = fixture.env
	return command
}

func (fixture pythonFixture) invoke(ctx ginkgo.SpecContext, expected int32, operation mngrv1.PythonCommand, args ...string) *mngrv1.PythonResult {
	ginkgo.GinkgoHelper()
	invocation := &mngrv1.PythonInvocation{Command: operation, Argv: args, TimeoutSeconds: 45}
	_, err := mngrv1.RefinePythonInvocation(invocation)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	commandCtx, cancel := context.WithTimeout(ctx, time.Duration(invocation.GetTimeoutSeconds())*time.Second)
	defer cancel()
	name := strings.ToLower(strings.TrimPrefix(invocation.GetCommand().String(), "PYTHON_COMMAND_"))
	command := fixture.command(commandCtx, fixture.executable, append([]string{name}, invocation.GetArgv()...)...)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		gomega.Expect(errors.As(err, &exit)).To(gomega.BeTrue(), "Python mngr %s: %v", name, err)
	}
	result := &mngrv1.PythonResult{CliExitCode: int32(command.ProcessState.ExitCode()), Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	_, err = mngrv1.RefinePythonResult(result)
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(result.GetCliExitCode()).To(gomega.Equal(expected), "Python mngr %s: %s", name, stderr.Bytes())
	return result
}

func TestPythonCommandLifecycleParity(t *testing.T) {
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Python command lifecycle parity")
}

var _ = ginkgo.Describe("Python command lifecycle", func() {
	ginkgo.It("matches local Go agent identity, output, and state transitions", func(ctx ginkgo.SpecContext) {
		python := newPythonFixture(ctx)
		local := NewLocalProvider()
		ginkgo.DeferCleanup(local.Close, ginkgo.NodeTimeout(5*time.Second))
		provider := NewMockParityProvider(gomock.NewController(ginkgo.GinkgoT()))
		// Verify typed dispatch while exercising the real provider on every call.
		provider.EXPECT().Name().Return(local.Name()).AnyTimes()
		provider.EXPECT().List(gomock.Any(), parityRequest(&mngrv1.ListRequest{Provider: "local"})).DoAndReturn(local.List).Times(4)
		goManager, err := New(provider)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		ginkgo.DeferCleanup(goManager.Close, ginkgo.NodeTimeout(5*time.Second))

		ginkgo.By("creating an agent, rejecting duplicate creation, and reusing the same identity")
		name := "contract-fixture"
		request := &mngrv1.CreateRequest{Name: name, AgentType: "command", Workspace: python.dir, Command: []string{"sleep", "150"}}
		provider.EXPECT().Create(gomock.Any(), parityRequest(request)).DoAndReturn(local.Create).Times(2)
		goAgent, err := goManager.Create(ctx, request)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		createArgs := []string{name, "--type", "command", "--no-connect", "--no-ensure-clean", "--format", "json", "--", "sleep", "150"}
		pythonCreated := python.invoke(ctx, 0, mngrv1.PythonCommand_PYTHON_COMMAND_CREATE, createArgs...)
		var pythonAgent, reused struct {
			ID string `json:"agent_id"`
		}
		gomega.Expect(json.Unmarshal(pythonCreated.GetStdout(), &pythonAgent)).To(gomega.Succeed())
		gomega.Expect(pythonAgent.ID).NotTo(gomega.BeEmpty())
		compareAgentLists(ctx, python, goManager)
		python.invoke(ctx, 1, mngrv1.PythonCommand_PYTHON_COMMAND_CREATE, createArgs...)
		_, err = goManager.Create(ctx, request)
		gomega.Expect(err).To(gomega.MatchError(ErrConflict))
		pythonReuse := python.invoke(ctx, 0, mngrv1.PythonCommand_PYTHON_COMMAND_CREATE, append([]string{"--reuse"}, createArgs...)...)
		gomega.Expect(json.Unmarshal(pythonReuse.GetStdout(), &reused)).To(gomega.Succeed())
		gomega.Expect(reused.ID).To(gomega.Equal(pythonAgent.ID))
		reuse := &mngrv1.CreateRequest{Name: name, Reuse: true}
		provider.EXPECT().Create(gomock.Any(), parityRequest(reuse)).DoAndReturn(local.Create)
		goReuse, err := goManager.Create(ctx, reuse)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(goReuse.GetId()).To(gomega.Equal(goAgent.GetId()))

		ginkgo.By("checking command output and each interface's exit status")
		goID := goAgent.GetId()
		command := "printf '%s' 'mngr contract output'"
		execute := &mngrv1.ExecRequest{Id: goID, ShellCommand: command}
		provider.EXPECT().Exec(gomock.Any(), parityRequest(execute)).DoAndReturn(local.Exec)
		goExec, err := goManager.Exec(ctx, execute)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(goExec.GetStdout()).NotTo(gomega.BeEmpty())
		pythonExec := python.invoke(ctx, 0, mngrv1.PythonCommand_PYTHON_COMMAND_EXEC, name, command)
		gomega.Expect(string(pythonExec.GetStdout())).To(gomega.HavePrefix(string(goExec.GetStdout())))
		python.invoke(ctx, 1, mngrv1.PythonCommand_PYTHON_COMMAND_EXEC, name, "exit 23")
		failedExec := &mngrv1.ExecRequest{Id: goID, ShellCommand: "exit 23"}
		provider.EXPECT().Exec(gomock.Any(), parityRequest(failedExec)).DoAndReturn(local.Exec)
		failed, err := goManager.Exec(ctx, failedExec)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		gomega.Expect(failed.GetExitCode()).To(gomega.Equal(int32(23)))

		ginkgo.By("stopping, restarting, and destroying the agent")
		stop := &mngrv1.StopRequest{Id: goID}
		provider.EXPECT().Stop(gomock.Any(), parityRequest(stop)).DoAndReturn(local.Stop).Times(2)
		python.invoke(ctx, 0, mngrv1.PythonCommand_PYTHON_COMMAND_STOP, name, "--format", "json")
		_, err = goManager.Stop(ctx, stop)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		compareAgentLists(ctx, python, goManager)
		start := &mngrv1.StartRequest{Id: goID}
		provider.EXPECT().Start(gomock.Any(), parityRequest(start)).DoAndReturn(local.Start)
		python.invoke(ctx, 0, mngrv1.PythonCommand_PYTHON_COMMAND_START, name, "--no-connect", "--no-resume", "--format", "json")
		_, err = goManager.Start(ctx, start)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		compareAgentLists(ctx, python, goManager)
		destroy := &mngrv1.DestroyRequest{Id: goID, Force: true}
		provider.EXPECT().Destroy(gomock.Any(), parityRequest(destroy)).DoAndReturn(local.Destroy)
		python.invoke(ctx, 0, mngrv1.PythonCommand_PYTHON_COMMAND_DESTROY, name, "--force", "--format", "json")
		_, err = goManager.Destroy(ctx, destroy)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		compareAgentLists(ctx, python, goManager)
		python.invoke(ctx, 1, mngrv1.PythonCommand_PYTHON_COMMAND_STOP, name)
		_, err = goManager.Stop(ctx, stop)
		gomega.Expect(err).To(gomega.MatchError(ErrNotFound))
	})
})

func parityRequest[T proto.Message](expected T) gomock.Matcher {
	snapshot := proto.CloneOf(expected)
	return gomock.Cond(func(actual T) bool { return proto.Equal(actual, snapshot) })
}

func compareAgentLists(ctx ginkgo.SpecContext, python pythonFixture, manager *Service) {
	ginkgo.GinkgoHelper()
	var result struct {
		Agents []struct {
			Name  string `json:"name"`
			State string `json:"state"`
			Type  string `json:"type"`
		} `json:"agents"`
	}
	observed := python.invoke(ctx, 0, mngrv1.PythonCommand_PYTHON_COMMAND_LIST, "--provider", "local", "--format", "json")
	gomega.Expect(json.Unmarshal(observed.GetStdout(), &result)).To(gomega.Succeed())
	agents, err := manager.List(ctx, &mngrv1.ListRequest{Provider: "local"})
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	gomega.Expect(agents.GetAgents()).To(gomega.HaveLen(len(result.Agents)))
	for index, agent := range agents.GetAgents() {
		expected := result.Agents[index]
		state := strings.TrimPrefix(agent.GetState().String(), "AGENT_STATE_")
		gomega.Expect(agent.GetName()).To(gomega.Equal(expected.Name))
		gomega.Expect(state).To(gomega.Equal(expected.State), "state of %s", expected.Name)
		gomega.Expect(agent.GetAgentType()).To(gomega.Equal(expected.Type), "type of %s", expected.Name)
	}
}
