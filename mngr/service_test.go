package mngr

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
	"google.golang.org/protobuf/reflect/protoregistry"
)

type namedProvider string

func (provider namedProvider) Name() string { return string(provider) }

func newTestService(t *testing.T, providers ...Provider) *Service {
	t.Helper()
	service, err := New(providers...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return service
}

func waitResult[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("operation did not finish")
		var zero T
		return zero
	}
}

func TestMutationOrderingAndProviderDispatch(t *testing.T) {
	manager := newTestService(t, namedProvider("remote"), namedProvider("local"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	held := make(chan struct{})
	release := make(chan struct{})
	completed := make(chan error, 1)
	operationError := errors.New("provider startup failed")
	go func() {
		_, err := StartWith(ctx, manager, &mngrv1.StartRequest{Id: "same"}, func(ctx context.Context, provider Provider, _ *mngrv1.StartRequest) (string, error) {
			close(held)
			if provider.Name() != "local" {
				return "", errors.New("default provider must be local")
			}
			select {
			case <-release:
				return "", operationError
			case <-ctx.Done():
				return "", ctx.Err()
			}
		})
		completed <- err
	}()
	waitResult(t, held)
	stop := func(_ context.Context, provider Provider, _ *mngrv1.StopRequest) (string, error) {
		return provider.Name(), nil
	}
	bounded, limit := context.WithTimeout(ctx, 50*time.Millisecond)
	defer limit()
	_, err := StopWith(bounded, manager, &mngrv1.StopRequest{Provider: "local", Id: "same"}, stop)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("same target stop finished before start released it: %v", err)
	}
	for _, target := range []*mngrv1.StopRequest{
		{Id: "other"},
		{Provider: "remote", Id: "same"},
	} {
		bounded, limit := context.WithTimeout(ctx, time.Second)
		name, err := StopWith(bounded, manager, target, stop)
		limit()
		if err != nil || name == "" {
			t.Fatalf("independent target was blocked: %q, %v", name, err)
		}
	}
	close(release)
	if err := waitResult(t, completed); !errors.Is(err, operationError) {
		t.Fatalf("startup returned %v", err)
	}
	name, err := StopWith(ctx, manager, &mngrv1.StopRequest{Id: "same"}, stop)
	if err != nil || name != "local" {
		t.Fatalf("failed startup did not release key: %q, %v", name, err)
	}
}

func TestCloseCancelsAndJoinsOwnedOperations(t *testing.T) {
	manager := newTestService(t, namedProvider("local"))
	accepted := make(chan struct{})
	canceled := make(chan struct{})
	finish := make(chan struct{})
	released := make(chan error, 1)
	release := sync.OnceFunc(func() { close(finish) })
	defer release()
	go func() {
		_, err := CreateWith(t.Context(), manager, &mngrv1.CreateRequest{}, func(ctx context.Context, _ Provider, _ *mngrv1.CreateRequest) (string, error) {
			close(accepted)
			<-ctx.Done()
			close(canceled)
			<-finish
			return "", ctx.Err()
		})
		released <- err
	}()
	waitResult(t, accepted)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := manager.Close(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("close returned before the operation drained: %v", err)
	}
	waitResult(t, canceled)
	if _, err := manager.Create(t.Context(), &mngrv1.CreateRequest{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("close did not prevent new admissions: %v", err)
	}
	release()
	if err := manager.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := waitResult(t, released); !errors.Is(err, context.Canceled) {
		t.Fatalf("joined operation returned %v", err)
	}
}

func TestStartRunDetachesRequestAndJoinsShutdown(t *testing.T) {
	manager := newTestService(t)
	type contextKey struct{}
	request, cancel := context.WithCancel(context.WithValue(t.Context(), contextKey{}, "caller"))
	defer cancel()
	running := make(chan context.Context, 1)
	joined := make(chan error, 1)
	agent := &mngrv1.Agent{Id: "refs/agents/example", Provider: "local"}
	if err := manager.StartRun(request, agent, func(ctx context.Context) {
		running <- ctx
		<-ctx.Done()
		joined <- ctx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	run := waitResult(t, running)
	cancel()
	if run.Err() != nil || run.Value(contextKey{}) != "caller" {
		t.Fatalf("run lost caller values or followed caller cancellation: %v", run.Err())
	}
	if err := manager.StartRun(t.Context(), agent, func(context.Context) {}); !errors.Is(err, ErrActiveRun) {
		t.Fatalf("duplicate run returned %v", err)
	}
	closers := make(chan error, 3)
	for range cap(closers) {
		go func() { closers <- manager.Close(t.Context()) }()
	}
	for range cap(closers) {
		if err := waitResult(t, closers); err != nil {
			t.Fatal(err)
		}
	}
	if err := waitResult(t, joined); !errors.Is(err, context.Canceled) {
		t.Fatalf("joined run returned %v", err)
	}
}

func TestRunWithPreservesRequestCancellation(t *testing.T) {
	manager := newTestService(t)
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := RunWith(request, manager, &mngrv1.Agent{Id: "example", Provider: "local"}, func(ctx context.Context) (int, error) {
			close(started)
			<-ctx.Done()
			return 0, ctx.Err()
		})
		result <- err
	}()
	waitResult(t, started)
	cancel()
	if err := waitResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("run returned %v", err)
	}
}

func TestLiquidValidationDoesNotRegisterAnExtension(t *testing.T) {
	service := newTestService(t, namedProvider("local"))
	_, err := service.Create(t.Context(), &mngrv1.CreateRequest{Name: strings.Repeat("i", 257)})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("generated input refinement did not run: %v", err)
	}
	_, err = protoregistry.GlobalTypes.FindExtensionByNumber("google.protobuf.FieldOptions", 51234)
	if !errors.Is(err, protoregistry.NotFound) {
		t.Fatalf("the runtime descriptor registered a compile-time extension: %v", err)
	}
}
