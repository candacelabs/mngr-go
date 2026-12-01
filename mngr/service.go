// Package mngr embeds agent management and provider dispatch in a Go process.
package mngr

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

var (
	ErrClosed      = errors.New("agent manager is closed")
	ErrProvider    = errors.New("provider is unavailable")
	ErrUnsupported = errors.New("provider does not support the operation")
	ErrNotFound    = errors.New("agent not found")
	ErrConflict    = errors.New("agent already exists")
	ErrActiveRun   = errors.New("agent already has an active run")
	ErrInvalid     = errors.New("invalid agent management request")
)

// Provider is an adapter for a named execution backend. Implement the
// operation interfaces that the backend supports.
type Provider interface {
	Name() string
}

type Creator interface {
	Create(context.Context, *mngrv1.CreateRequest) (*mngrv1.Agent, error)
}

type Lister interface {
	List(context.Context, *mngrv1.ListRequest) (*mngrv1.ListResponse, error)
}

type Inspector interface {
	Inspect(context.Context, *mngrv1.InspectRequest) (*mngrv1.Agent, error)
}

type Starter interface {
	Start(context.Context, *mngrv1.StartRequest) (*mngrv1.Agent, error)
}

type Stopper interface {
	Stop(context.Context, *mngrv1.StopRequest) (*mngrv1.Agent, error)
}

type Destroyer interface {
	Destroy(context.Context, *mngrv1.DestroyRequest) (*mngrv1.Agent, error)
}

type Executor interface {
	Exec(context.Context, *mngrv1.ExecRequest) (*mngrv1.ExecResponse, error)
}

// Service owns admission, provider dispatch, per-target mutation ordering,
// and the lifetime of its admitted operations and run watchers. Providers
// own the underlying agents and their durable state.
type Service struct {
	providers map[string]Provider
	names     []string
	preferred string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu        sync.Mutex
	closed    bool
	active    int
	mutations map[target]*mutation
	runs      map[target]struct{}
}

type target struct {
	provider string
	agent    string
	isName   bool
}

type mutation struct {
	token chan struct{}
	users int
}

// New registers the providers the caller owns. The local provider is the
// default when registered, otherwise the first named provider is the default.
func New(providers ...Provider) (*Service, error) {
	service := &Service{
		providers: make(map[string]Provider, len(providers)),
		done:      make(chan struct{}),
		mutations: make(map[target]*mutation),
		runs:      make(map[target]struct{}),
	}
	for _, provider := range providers {
		if provider == nil {
			return nil, fmt.Errorf("%w: nil provider", ErrInvalid)
		}
		name := provider.Name()
		if name == "" {
			return nil, fmt.Errorf("%w: empty provider name", ErrInvalid)
		}
		if _, exists := service.providers[name]; exists {
			return nil, fmt.Errorf("%w: duplicate provider %q", ErrInvalid, name)
		}
		service.providers[name] = provider
		service.names = append(service.names, name)
		if service.preferred == "" || name == "local" {
			service.preferred = name
		}
	}
	sort.Strings(service.names)
	service.ctx, service.cancel = context.WithCancel(context.Background())
	return service, nil
}

func (service *Service) provider(name string) (Provider, error) {
	if name == "" {
		name = service.preferred
	}
	provider, exists := service.providers[name]
	if !exists {
		return nil, fmt.Errorf("%w: %q", ErrProvider, name)
	}
	return provider, nil
}

func (service *Service) admit(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	service.mu.Lock()
	if service.closed {
		service.mu.Unlock()
		return nil, nil, ErrClosed
	}
	service.active++
	service.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(service.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
		service.mu.Lock()
		defer service.mu.Unlock()
		service.active--
		service.signalDrained()
	}, nil
}

func (service *Service) signalDrained() {
	if service.closed && service.active == 0 {
		close(service.done)
	}
}

// Close stops admission, cancels owned work, and waits for it to finish.
// Provider resources can outlive the service and are managed by the caller.
// A timed-out Close can be retried.
func (service *Service) Close(ctx context.Context) error {
	service.mu.Lock()
	if !service.closed {
		service.closed = true
		service.cancel()
		service.signalDrained()
	}
	service.mu.Unlock()

	select {
	case <-service.done:
		return nil
	default:
	}
	select {
	case <-service.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (service *Service) acquire(ctx context.Context, key target) (func(), error) {
	// Auto-named creates are independent. The provider must assign unique IDs.
	if key.agent == "" {
		return func() {}, ctx.Err()
	}
	service.mu.Lock()
	entry := service.mutations[key]
	if entry == nil {
		entry = &mutation{token: make(chan struct{}, 1)}
		entry.token <- struct{}{}
		service.mutations[key] = entry
	}
	entry.users++
	service.mu.Unlock()

	select {
	case <-ctx.Done():
		service.releaseMutation(key, entry)
		return nil, ctx.Err()
	case <-entry.token:
	}
	release := func() {
		entry.token <- struct{}{}
		service.releaseMutation(key, entry)
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (service *Service) releaseMutation(key target, entry *mutation) {
	service.mu.Lock()
	defer service.mu.Unlock()
	entry.users--
	if entry.users == 0 {
		delete(service.mutations, key)
	}
}
