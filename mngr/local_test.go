package mngr

import (
	"context"
	"errors"
	"testing"
	"time"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

func localTestService(t *testing.T) *Service {
	t.Helper()
	local := NewLocalProvider()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := local.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return newTestService(t, local)
}

func TestLocalCommandAgentLifecycle(t *testing.T) {
	service := localTestService(t)
	ctx := t.Context()
	request := &mngrv1.CreateRequest{
		Name:      "command-fixture",
		Command:   []string{"sleep", "150"},
		Workspace: t.TempDir(),
		Env:       map[string]string{"MNGR_FIXTURE": "literal $HOME"},
	}
	agent, err := service.Create(ctx, request)
	if err != nil || agent.GetPid() == 0 || agent.GetState() != mngrv1.AgentState_AGENT_STATE_WAITING {
		t.Fatalf("create: %v, %v", agent, err)
	}
	id := agent.GetId()
	if _, err := service.Create(ctx, request); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}
	reused, err := service.Create(ctx, &mngrv1.CreateRequest{Name: request.GetName(), Reuse: true})
	if err != nil || reused.GetId() != id || reused.GetPid() != agent.GetPid() {
		t.Fatalf("reuse created another agent: %v, %v", reused, err)
	}
	list, err := service.List(ctx, &mngrv1.ListRequest{States: []mngrv1.AgentState{mngrv1.AgentState_AGENT_STATE_WAITING}})
	if err != nil || len(list.GetAgents()) != 1 || list.GetAgents()[0].GetId() != id {
		t.Fatalf("list: %v, %v", list, err)
	}
	executed, err := service.Exec(ctx, &mngrv1.ExecRequest{Id: id, ShellCommand: "printf '%s' \"$MNGR_FIXTURE\"; exit 23"})
	if err != nil || executed.GetExitCode() != 23 || string(executed.GetStdout()) != request.GetEnv()["MNGR_FIXTURE"] {
		t.Fatalf("exec: %v, %v", executed, err)
	}
	if _, err := service.Destroy(ctx, &mngrv1.DestroyRequest{Id: id}); !errors.Is(err, ErrConflict) {
		t.Fatalf("destroying running agent without force: %v", err)
	}
	stopped, err := service.Stop(ctx, &mngrv1.StopRequest{Id: id})
	if err != nil || stopped.GetState() != mngrv1.AgentState_AGENT_STATE_STOPPED || stopped.GetPid() != 0 {
		t.Fatalf("stop: %v, %v", stopped, err)
	}
	restarted, err := service.Start(ctx, &mngrv1.StartRequest{Id: id})
	if err != nil || restarted.GetId() != id || restarted.GetPid() == 0 || restarted.GetPid() == agent.GetPid() {
		t.Fatalf("start: %v, %v", restarted, err)
	}
	if _, err := service.Destroy(ctx, &mngrv1.DestroyRequest{Id: id, Force: true}); err != nil {
		t.Fatal(err)
	}
	list, err = service.List(ctx, &mngrv1.ListRequest{})
	if err != nil || len(list.GetAgents()) != 0 {
		t.Fatalf("after destroy: %v, %v", list, err)
	}
	if _, err := service.Stop(ctx, &mngrv1.StopRequest{Id: id}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stop after destroy: %v", err)
	}
}

func TestLocalExecBoundsOutput(t *testing.T) {
	service := localTestService(t)
	ctx := t.Context()
	agent, err := service.Create(ctx, &mngrv1.CreateRequest{Command: []string{"sleep", "150"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Exec(ctx, &mngrv1.ExecRequest{
		Id:   agent.GetId(),
		Argv: []string{"head", "-c", "1100000", "/dev/zero"},
	})
	if err != nil || result.GetExitCode() != 0 {
		t.Fatal(err)
	}
	if len(result.GetStdout()) != maxExecOutput || !result.GetStdoutTruncated() {
		t.Fatalf("output length %d, truncated %t", len(result.GetStdout()), result.GetStdoutTruncated())
	}
}
