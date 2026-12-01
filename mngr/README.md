# Go SDK

```sh
go get github.com/candacelabs/mngr-go/mngr@v0.1.0
```

```go
package main

import (
    "context"
    "fmt"
    "log"

    "github.com/candacelabs/mngr-go/mngr"
    mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
)

func main() {
    ctx := context.Background()
    local := mngr.NewLocalProvider()
    defer local.Close(ctx)
    manager, err := mngr.New(local)
    if err != nil {
        log.Fatal(err)
    }
    defer manager.Close(ctx)

    agent, err := manager.Create(ctx, &mngrv1.CreateRequest{
        Name: "example", AgentType: "command", Command: []string{"sleep", "60"},
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("%s is %s\n", agent.GetId(), agent.GetState())
}
```

Register one provider per backend and implement the lifecycle interfaces it
supports. The service validates requests, selects the provider, and serializes
mutations of the same provider-owned ID. Mutations of different IDs can proceed
concurrently. Listing calls providers in name order and returns partial results
with any provider errors. Create conflicts are ordered by provider and requested
name, and providers enforce their own uniqueness and durable state.

`StartRun` preserves request values and hands cancellation to the service.
`RunWith` retains caller cancellation for synchronous runs. `Close` stops
admission, cancels work, and joins it. The embedding application owns provider
shutdown and durable resource state. The built-in local provider uses the
current host's filesystem and permissions, manages Linux process groups, and
keeps its agent records for the lifetime of that provider process.

## Contracts

The [management contract](../proto/mngr/v1/management.proto) owns the generated
Go messages, native refinements, and
[OpenAPI document](../proto/mngr/v1/management.swagger.json). Providers can use
their own persistence, including SQL generated with sqlc, behind this
interface. Loading the SDK does not open a database or listen on a network port.

The [Python contract](../proto/mngr/v1/python_mngr.proto) records the existing
Python agent-management command catalog, subprocess arguments, and CLI
results. The CLI continues to interpret its address syntax, flags and
optional plugin commands. The parity test compares the local command-agent
lifecycle, name reuse, membership and command output against Python mngr.
Python uses Git worktrees and tmux for that scenario. Go's local provider
starts a subprocess in the supplied workspace. Python's CLI aggregates
`exec` errors into exit 1, while Go returns the subprocess's exit code.

```sh
go test -race ./...
MNGR_PYTHON_PARITY_BIN=/path/to/mngr go test ./mngr -run TestPythonCommandLifecycleParity
```

The Python test creates a temporary Git workspace and tmux namespace on Linux.

## Regeneration

The generated bindings build from public Go dependencies. To regenerate them,
use the Liquid Proto revision pinned in
[generate-go-sdk.sh](../scripts/generate-go-sdk.sh). Put `protoc` 36.2,
`protoc-gen-go` 1.36.12 and `protoc-gen-openapiv2` 2.26.3 on `PATH` and run
the script from the repository root.

```sh
LIQUID_PROTO_DIR=/path/to/pinned/liquidproto \
  PROTOC_INCLUDE_DIR=/path/to/protoc/include bash scripts/generate-go-sdk.sh
```

The Liquid Proto compiler receives the annotated descriptors. The wire bindings
and OpenAPI use a projection that removes compile-time-only annotations, so
consumers can link the generated messages alongside their own validators.

## Declarativity

The initial SDK commit added 5,820 lines. Four generated Go binding files and
the generated Swagger document account for 3,762 lines, or 64.6%. The six
dependency checksums in `go.sum` count toward the total. Reproduce the baseline
with `git diff --numstat 4a067857b6^ 4a067857b6` and sum the files emitted by the
generation script. [Initial SDK commit](https://github.com/candacelabs/mngr-go/commit/4a067857b6d99f6f9323541ff2847c0b2f01dacc)

Track generated share alongside the handwritten implementation a contract
replaces and the number of places that own the same rule. For example,
`PythonCommand` now owns the MCP command catalog. The Python server and the
packaged lifecycle check consume the same descriptor-derived JSON. Changing a
command requires one declaration and regeneration.
