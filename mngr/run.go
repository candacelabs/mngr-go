package mngr

import (
	"context"
	"fmt"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

// StartRun accepts a provider-owned agent and starts an owned run watcher.
// Request values are preserved, while cancellation belongs to the service
// once StartRun has accepted the run.
func (service *Service) StartRun(ctx context.Context, agent *mngrv1.Agent, work func(context.Context)) error {
	if work == nil {
		return fmt.Errorf("%w: missing agent run", ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	run, finish, err := service.admitRun(context.WithoutCancel(ctx), agent)
	if err != nil {
		return err
	}
	go func() {
		defer finish()
		work(run)
	}()
	return nil
}

// RunWith runs a provider-owned agent synchronously. The caller and service
// can both cancel it. Close waits for the run to return.
func RunWith[T any](ctx context.Context, service *Service, agent *mngrv1.Agent, work func(context.Context) (T, error)) (T, error) {
	var zero T
	if work == nil {
		return zero, fmt.Errorf("%w: missing agent run", ErrInvalid)
	}
	ctx, finish, err := service.admitRun(ctx, agent)
	if err != nil {
		return zero, err
	}
	defer finish()
	return work(ctx)
}

func (service *Service) admitRun(ctx context.Context, agent *mngrv1.Agent) (context.Context, func(), error) {
	if _, err := mngrv1.RefineAgent(agent); err != nil {
		return nil, nil, input(err)
	}
	ctx, finish, err := service.admit(ctx)
	if err != nil {
		return nil, nil, err
	}
	key := target{provider: agent.GetProvider(), agent: agent.GetId()}
	service.mu.Lock()
	_, occupied := service.runs[key]
	if occupied {
		service.mu.Unlock()
		finish()
		return nil, nil, fmt.Errorf("%w: %s", ErrActiveRun, key.agent)
	}
	service.runs[key] = struct{}{}
	service.mu.Unlock()
	return ctx, func() {
		service.mu.Lock()
		delete(service.runs, key)
		service.mu.Unlock()
		finish()
	}, nil
}
