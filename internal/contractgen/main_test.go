package main

import (
	"bytes"
	"os"
	"testing"

	mngrv1 "github.com/candacelabs/mngr-go/proto/mngr/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestAgentManagementCatalogMatchesWireContract(t *testing.T) {
	contract := protodesc.ToFileDescriptorProto(mngrv1.File_proto_mngr_v1_python_mngr_proto)
	input, err := proto.Marshal(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{contract}})
	if err != nil {
		t.Fatal(err)
	}
	generated, err := projectAgentManagementCatalog(input)
	if err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile("../../libs/mngr/imbue/mngr/plugins/agent_management_commands.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(committed, generated) {
		t.Fatal("agent management catalog is stale: regenerate it with scripts/generate-go-sdk.sh")
	}
}
