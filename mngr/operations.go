package mngr

import (
	"context"
	"errors"
	"fmt"
	"slices"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

func input(err error) error {
	if err == nil {
		return nil
	}
	return errors.Join(ErrInvalid, err)
}

func call[T any](ctx context.Context, service *Service, key target, mutation bool, operation func(context.Context, Provider) (T, error)) (T, error) {
	var zero T
	ctx, finish, err := service.admit(ctx)
	if err != nil {
		return zero, err
	}
	defer finish()
	provider, err := service.provider(key.provider)
	if err != nil {
		return zero, err
	}
	key.provider = provider.Name()
	if mutation {
		release, err := service.acquire(ctx, key)
		if err != nil {
			return zero, err
		}
		defer release()
	}
	return operation(ctx, provider)
}

// Create provisions an agent through the selected provider.
func (service *Service) Create(ctx context.Context, request *mngrv1.CreateRequest) (*mngrv1.Agent, error) {
	return CreateWith(ctx, service, request, func(ctx context.Context, provider Provider, request *mngrv1.CreateRequest) (*mngrv1.Agent, error) {
		creator, ok := provider.(Creator)
		if !ok {
			return nil, ErrUnsupported
		}
		return checkedAgent(provider, func() (*mngrv1.Agent, error) { return creator.Create(ctx, request) })
	})
}

// CreateWith applies the same typed validation, scoped provider dispatch
// and mutation ordering as Create and preserves a caller-owned result.
func CreateWith[T any](ctx context.Context, service *Service, request *mngrv1.CreateRequest, create func(context.Context, Provider, *mngrv1.CreateRequest) (T, error)) (T, error) {
	var zero T
	if _, err := mngrv1.RefineCreateRequest(request); err != nil {
		return zero, input(err)
	}
	if create == nil {
		return zero, fmt.Errorf("%w: missing create operation", ErrInvalid)
	}
	return call(ctx, service, target{provider: request.GetProvider(), agent: request.GetName(), isName: true}, true, func(ctx context.Context, provider Provider) (T, error) {
		return create(ctx, provider, request)
	})
}

// List asks the selected providers for agents, orders providers by name, and
// applies the state filter and limit after collection. Partial results are
// returned with provider errors, so reachable agents remain inspectable.
func (service *Service) List(ctx context.Context, request *mngrv1.ListRequest) (*mngrv1.ListResponse, error) {
	agents, err := ListWith(ctx, service, request, listAgents)
	if agents == nil && err != nil {
		return nil, err
	}
	return &mngrv1.ListResponse{Agents: agents}, err
}

// ListWith dispatches reads to the selected providers and applies the limit
// to the aggregate. The callback applies any filter to its own result type.
func ListWith[T any](ctx context.Context, service *Service, request *mngrv1.ListRequest, list func(context.Context, Provider, *mngrv1.ListRequest) ([]T, error)) ([]T, error) {
	if _, err := mngrv1.RefineListRequest(request); err != nil {
		return nil, input(err)
	}
	if list == nil {
		return nil, fmt.Errorf("%w: missing list operation", ErrInvalid)
	}
	ctx, finish, err := service.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	names := service.names
	if request.GetProvider() != "" {
		names = []string{request.GetProvider()}
	}
	result := make([]T, 0)
	var issues []error
	for _, name := range names {
		items, err := listProvider(ctx, service, name, request.GetStates(), list)
		result = append(result, items...)
		if err != nil {
			issues = append(issues, fmt.Errorf("list %s: %w", name, err))
		}
	}
	if limit := request.GetLimit(); limit != 0 && uint64(len(result)) > uint64(limit) {
		result = result[:limit]
	}
	return result, errors.Join(issues...)
}

func listProvider[T any](ctx context.Context, service *Service, name string, states []mngrv1.AgentState, list func(context.Context, Provider, *mngrv1.ListRequest) ([]T, error)) ([]T, error) {
	provider, err := service.provider(name)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return list(ctx, provider, &mngrv1.ListRequest{Provider: name, States: slices.Clone(states)})
}

func listAgents(ctx context.Context, provider Provider, request *mngrv1.ListRequest) ([]*mngrv1.Agent, error) {
	lister, ok := provider.(Lister)
	if !ok {
		return nil, ErrUnsupported
	}
	response, err := lister.List(ctx, request)
	var agents []*mngrv1.Agent
	for _, agent := range response.GetAgents() {
		if err := checkAgent(provider, agent); err != nil {
			return agents, err
		}
		if len(request.GetStates()) == 0 || slices.Contains(request.GetStates(), agent.GetState()) {
			agents = append(agents, agent)
		}
	}
	return agents, err
}

// Inspect reads one provider-owned agent.
func (service *Service) Inspect(ctx context.Context, request *mngrv1.InspectRequest) (*mngrv1.Agent, error) {
	return InspectWith(ctx, service, request, func(ctx context.Context, provider Provider, request *mngrv1.InspectRequest) (*mngrv1.Agent, error) {
		inspector, ok := provider.(Inspector)
		if !ok {
			return nil, ErrUnsupported
		}
		return checkedAgent(provider, func() (*mngrv1.Agent, error) { return inspector.Inspect(ctx, request) })
	})
}

// InspectWith applies typed provider dispatch and preserves a caller-owned
// projection of the agent.
func InspectWith[T any](ctx context.Context, service *Service, request *mngrv1.InspectRequest, inspect func(context.Context, Provider, *mngrv1.InspectRequest) (T, error)) (T, error) {
	var zero T
	if _, err := mngrv1.RefineInspectRequest(request); err != nil {
		return zero, input(err)
	}
	if inspect == nil {
		return zero, fmt.Errorf("%w: missing inspect operation", ErrInvalid)
	}
	return call(ctx, service, target{provider: request.GetProvider(), agent: request.GetId()}, false, func(ctx context.Context, provider Provider) (T, error) {
		return inspect(ctx, provider, request)
	})
}

// Start starts a previously created agent on the selected provider.
func (service *Service) Start(ctx context.Context, request *mngrv1.StartRequest) (*mngrv1.Agent, error) {
	return StartWith(ctx, service, request, func(ctx context.Context, provider Provider, request *mngrv1.StartRequest) (*mngrv1.Agent, error) {
		starter, ok := provider.(Starter)
		if !ok {
			return nil, ErrUnsupported
		}
		return checkedAgent(provider, func() (*mngrv1.Agent, error) { return starter.Start(ctx, request) })
	})
}

// StartWith applies the same typed dispatch as Start and preserves a
// caller-owned result. Keep the callback limited to startup so Stop can
// acquire the target after startup completes.
func StartWith[T any](ctx context.Context, service *Service, request *mngrv1.StartRequest, start func(context.Context, Provider, *mngrv1.StartRequest) (T, error)) (T, error) {
	var zero T
	if _, err := mngrv1.RefineStartRequest(request); err != nil {
		return zero, input(err)
	}
	if start == nil {
		return zero, fmt.Errorf("%w: missing start operation", ErrInvalid)
	}
	return call(ctx, service, target{provider: request.GetProvider(), agent: request.GetId()}, true, func(ctx context.Context, provider Provider) (T, error) {
		return start(ctx, provider, request)
	})
}

// Stop stops an agent without destroying its provider metadata.
func (service *Service) Stop(ctx context.Context, request *mngrv1.StopRequest) (*mngrv1.Agent, error) {
	return StopWith(ctx, service, request, func(ctx context.Context, provider Provider, request *mngrv1.StopRequest) (*mngrv1.Agent, error) {
		stopper, ok := provider.(Stopper)
		if !ok {
			return nil, ErrUnsupported
		}
		return checkedAgent(provider, func() (*mngrv1.Agent, error) { return stopper.Stop(ctx, request) })
	})
}

// StopWith applies the same typed dispatch as Stop and preserves a
// caller-owned result.
func StopWith[T any](ctx context.Context, service *Service, request *mngrv1.StopRequest, stop func(context.Context, Provider, *mngrv1.StopRequest) (T, error)) (T, error) {
	var zero T
	if _, err := mngrv1.RefineStopRequest(request); err != nil {
		return zero, input(err)
	}
	if stop == nil {
		return zero, fmt.Errorf("%w: missing stop operation", ErrInvalid)
	}
	return call(ctx, service, target{provider: request.GetProvider(), agent: request.GetId()}, true, func(ctx context.Context, provider Provider) (T, error) {
		return stop(ctx, provider, request)
	})
}

// Destroy removes an agent and releases its provider-owned resources.
func (service *Service) Destroy(ctx context.Context, request *mngrv1.DestroyRequest) (*mngrv1.Agent, error) {
	if _, err := mngrv1.RefineDestroyRequest(request); err != nil {
		return nil, input(err)
	}
	return call(ctx, service, target{provider: request.GetProvider(), agent: request.GetId()}, true, func(ctx context.Context, provider Provider) (*mngrv1.Agent, error) {
		destroyer, ok := provider.(Destroyer)
		if !ok {
			return nil, ErrUnsupported
		}
		return checkedAgent(provider, func() (*mngrv1.Agent, error) { return destroyer.Destroy(ctx, request) })
	})
}

// Exec runs a command on the selected agent's provider.
func (service *Service) Exec(ctx context.Context, request *mngrv1.ExecRequest) (*mngrv1.ExecResponse, error) {
	if _, err := mngrv1.RefineExecRequest(request); err != nil {
		return nil, input(err)
	}
	if (len(request.GetArgv()) > 0) == (request.GetShellCommand() != "") {
		return nil, fmt.Errorf("%w: provide exactly one command form", ErrInvalid)
	}
	return call(ctx, service, target{provider: request.GetProvider(), agent: request.GetId()}, false, func(ctx context.Context, provider Provider) (*mngrv1.ExecResponse, error) {
		executor, ok := provider.(Executor)
		if !ok {
			return nil, ErrUnsupported
		}
		response, err := executor.Exec(ctx, request)
		if err != nil {
			return response, err
		}
		_, err = mngrv1.RefineExecResponse(response)
		return response, err
	})
}

func checkedAgent(provider Provider, operation func() (*mngrv1.Agent, error)) (*mngrv1.Agent, error) {
	agent, err := operation()
	if err != nil {
		return agent, err
	}
	return agent, checkAgent(provider, agent)
}

func checkAgent(provider Provider, agent *mngrv1.Agent) error {
	if _, err := mngrv1.RefineAgent(agent); err != nil {
		return err
	}
	if agent.GetProvider() != provider.Name() {
		return fmt.Errorf("provider %q returned agent belonging to %q", provider.Name(), agent.GetProvider())
	}
	return nil
}
