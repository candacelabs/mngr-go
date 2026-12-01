// Command contractgen prepares runtime artifacts from the mngr contracts.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	annotationFile = "refine/refine.proto"
	annotationTag  = 51234
	oldRuntime     = "github.com/candacelabs/liquidproto/refine"
	newRuntime     = "github.com/candacelabs/mngr-go/internal/refinement"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) != 4 {
		log.Fatal("usage: contractgen wire|runtime|agent-management-catalog INPUT OUTPUT")
	}
	raw, err := os.ReadFile(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	switch os.Args[1] {
	case "wire":
		raw, err = projectDescriptor(raw)
	case "agent-management-catalog":
		raw, err = projectAgentManagementCatalog(raw)
	case "runtime":
		if strings.Count(string(raw), oldRuntime) != 1 {
			log.Fatal("generated refinement import changed")
		}
		raw = []byte(strings.Replace(string(raw), oldRuntime, newRuntime, 1))
	default:
		log.Fatal("unknown projection ", os.Args[1])
	}
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[3], raw, 0o644); err != nil {
		log.Fatal(err)
	}
}

func projectAgentManagementCatalog(raw []byte) ([]byte, error) {
	var image descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &image); err != nil {
		return nil, err
	}
	files, err := protodesc.NewFiles(&image)
	if err != nil {
		return nil, err
	}
	command, err := files.FindDescriptorByName("mngr.v1.PythonCommand")
	if err != nil {
		return nil, err
	}
	enum, ok := command.(protoreflect.EnumDescriptor)
	if !ok {
		return nil, fmt.Errorf("PythonCommand must be an enum")
	}
	values := enum.Values()
	catalog := struct {
		GeneratedFrom string   `json:"generatedFrom"`
		Commands      []string `json:"commands"`
	}{GeneratedFrom: enum.ParentFile().Path()}
	for i := 0; i < values.Len(); i++ {
		value := values.Get(i)
		if value.Number() == 0 {
			continue
		}
		name, ok := strings.CutPrefix(string(value.Name()), "PYTHON_COMMAND_")
		if !ok || name == "" {
			return nil, fmt.Errorf("unexpected PythonCommand name %s", value.Name())
		}
		catalog.Commands = append(catalog.Commands, strings.ToLower(name))
	}
	slices.Sort(catalog.Commands)
	raw, err = json.MarshalIndent(catalog, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func projectDescriptor(raw []byte) ([]byte, error) {
	var image descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &image); err != nil {
		return nil, err
	}
	for _, file := range image.GetFile() {
		index := slices.Index(file.GetDependency(), annotationFile)
		if index < 0 {
			continue
		}
		// This contract uses one private annotation import. Refuse changed
		// dependency shape rather than silently reindexing descriptor links.
		if len(file.GetDependency()) != 1 || len(file.GetPublicDependency()) != 0 || len(file.GetWeakDependency()) != 0 {
			return nil, fmt.Errorf("unexpected dependencies in %s", file.GetName())
		}
		file.Dependency = nil
		for _, message := range file.GetMessageType() {
			if err := projectMessage(message); err != nil {
				return nil, err
			}
		}
	}
	image.File = slices.DeleteFunc(image.GetFile(), func(file *descriptorpb.FileDescriptorProto) bool {
		return file.GetName() == annotationFile || file.GetName() == "google/protobuf/descriptor.proto"
	})
	return proto.MarshalOptions{Deterministic: true}.Marshal(&image)
}

func projectMessage(message *descriptorpb.DescriptorProto) error {
	for _, field := range message.GetField() {
		options := field.GetOptions()
		if options == nil {
			continue
		}
		fields := options.ProtoReflect().GetUnknown()
		var retained []byte
		for len(fields) > 0 {
			tag, _, count := protowire.ConsumeField(fields)
			if count < 0 {
				return protowire.ParseError(count)
			}
			if tag != annotationTag {
				retained = append(retained, fields[:count]...)
			}
			fields = fields[count:]
		}
		options.ProtoReflect().SetUnknown(retained)
	}
	for _, nested := range message.GetNestedType() {
		if err := projectMessage(nested); err != nil {
			return err
		}
	}
	return nil
}
