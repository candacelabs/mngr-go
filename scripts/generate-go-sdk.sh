#!/usr/bin/env bash
set -euo pipefail

: "${LIQUID_PROTO_DIR:?set to the pinned Liquid Proto checkout}"
: "${PROTOC_INCLUDE_DIR:?set to the directory containing google/protobuf/descriptor.proto}"

liquid_revision=3cd575b2dcf065c96aaeb1df3b70041df1e26d87
if [[ "$(git -C "$LIQUID_PROTO_DIR" rev-parse HEAD)" != "$liquid_revision" ]]; then
    printf 'expected Liquid Proto revision %s\n' "$liquid_revision" >&2
    exit 1
fi
generation_dir=$(mktemp -d)
trap 'rm -rf "$generation_dir"' EXIT
module=github.com/candacelabs/mngr-go
management=proto/mngr/v1/management.proto
python=proto/mngr/v1/python_mngr.proto

(
    cd "$LIQUID_PROTO_DIR"
    go build -trimpath -o "$generation_dir/protoc-gen-go-liquid" ./cmd/protoc-gen-go-liquid
)
protoc -I . -I "$LIQUID_PROTO_DIR" -I "$PROTOC_INCLUDE_DIR" \
    --include_imports --include_source_info --descriptor_set_out="$generation_dir/liquid.pb" \
    --plugin="protoc-gen-go-liquid=$generation_dir/protoc-gen-go-liquid" \
    --go-liquid_out="module=$module:$generation_dir" "$management" "$python"
go run ./internal/contractgen wire "$generation_dir/liquid.pb" "$generation_dir/wire.pb"
go run ./internal/contractgen agent-management-catalog "$generation_dir/wire.pb" \
    libs/mngr/imbue/mngr/plugins/agent_management_commands.json
for contract in "$management" "$python"; do
    go run ./internal/contractgen runtime "$generation_dir/${contract%.proto}_refine.pb.go" "${contract%.proto}_refine.pb.go"
done
protoc --descriptor_set_in="$generation_dir/wire.pb" --go_out="module=$module:." "$management" "$python"
protoc --descriptor_set_in="$generation_dir/wire.pb" \
    --openapiv2_out="generate_unbound_methods=true:." "$management"
