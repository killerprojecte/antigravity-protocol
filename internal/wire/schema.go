package wire

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

const (
	ccpaRequest    = "google.internal.cloud.code.v1internal.GenerateContentRequest"
	ccpaResponse   = "google.internal.cloud.code.v1internal.GenerateContentResponse"
	aicodeRequest  = "google.gca.aicode.v1main.GenerateContentRequest"
	aicodeResponse = "google.gca.aicode.v1main.GenerateContentResponse"
	controlPrefix  = "google.internal.cloud.code.v1internal."
)

// Extracted public wire descriptors from the pinned CLI. The dependency closure
// is intentionally complete so Any, Struct, optional presence and enums retain
// their actual wire semantics, including future enum numbers.
//
//go:embed schema/antigravity-1.5.30-descriptors.pb
var descriptorBytes []byte

var schemaOnce sync.Once
var schemaFiles *protoregistry.Files
var schemaTypes *dynamicpb.Types
var schemaErr error

func loadSchema() error {
	schemaOnce.Do(func() {
		set := new(descriptorpb.FileDescriptorSet)
		if schemaErr = proto.Unmarshal(descriptorBytes, set); schemaErr != nil {
			return
		}
		// The internal Google compiler permits annotations extending Api/Method
		// in proto3. Public Go protodesc intentionally rejects such extensions.
		// They annotate API descriptions, never native inference message fields;
		// remove only these declarations from the in-memory reflection copy.
		for _, file := range set.File {
			for _, descriptor := range file.MessageType {
				normalizeLegacyMessageSets(descriptor)
			}
			file.Extension = supportedExtensions(file.Extension)
			for _, descriptor := range file.MessageType {
				normalizeExtensions(descriptor)
			}
		}
		schemaFiles, schemaErr = protodesc.NewFiles(set)
		if schemaErr == nil {
			schemaTypes = dynamicpb.NewTypes(schemaFiles)
		}
	})
	return schemaErr
}

func supportedExtensions(fields []*descriptorpb.FieldDescriptorProto) []*descriptorpb.FieldDescriptorProto {
	result := fields[:0]
	for _, field := range fields {
		if strings.HasPrefix(field.GetExtendee(), ".google.protobuf.") && strings.HasSuffix(field.GetExtendee(), "Options") {
			result = append(result, field)
		}
	}
	return result
}

func normalizeExtensions(descriptor *descriptorpb.DescriptorProto) {
	descriptor.Extension = supportedExtensions(descriptor.Extension)
	for _, child := range descriptor.NestedType {
		normalizeExtensions(child)
	}
}

// MessageSet is only used by legacy descriptor annotations in this closure;
// none of the native request/response roots contain one. Public Go protobuf
// requires an opt-in build tag for its legacy wire format. Reflection over the
// unused annotation container does not need that wire encoding option.
func normalizeLegacyMessageSets(descriptor *descriptorpb.DescriptorProto) {
	if descriptor.GetOptions().GetMessageSetWireFormat() {
		descriptor.Options.MessageSetWireFormat = nil
		descriptor.ExtensionRange = nil
	}
	for _, child := range descriptor.NestedType {
		normalizeLegacyMessageSets(child)
	}
}

func message(name string) (*dynamicpb.Message, error) {
	if err := loadSchema(); err != nil {
		return nil, fmt.Errorf("load native protocol schema: %w", err)
	}
	d, err := schemaFiles.FindDescriptorByName(protoreflect.FullName(name))
	if err != nil {
		return nil, err
	}
	md, ok := d.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a message", name)
	}
	return dynamicpb.NewMessage(md), nil
}

// marshalMessage uses the original ProtoJSON schema instead of accepting a
// guessed Gemini-shaped object. Unknown request fields are rejected locally.
func marshalMessage(name string, value protocol.Object, numeric bool) ([]byte, error) {
	m, err := message(name)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if err = (protojson.UnmarshalOptions{Resolver: schemaTypes}).Unmarshal(raw, m); err != nil {
		return nil, fmt.Errorf("invalid native %s request: %w", name, err)
	}
	return (protojson.MarshalOptions{UseEnumNumbers: numeric, Resolver: schemaTypes}).Marshal(m)
}

func decodeMessage(name string, raw []byte) (protocol.Object, bool, error) {
	m, err := message(name)
	if err != nil {
		return nil, false, err
	}
	// The native decoder ignores unknown protobuf fields. The verified 1.5.30
	// descriptor recognizes current additions; unknown fields and JSON aliases
	// must not be merged back into its canonical message projection.
	if err = (protojson.UnmarshalOptions{DiscardUnknown: true, Resolver: schemaTypes}).Unmarshal(raw, m); err != nil {
		return nil, false, fmt.Errorf("invalid native %s response: %w", name, err)
	}
	if proto.Size(m) == 0 {
		// Unknown/empty SSE payloads are not model responses. The complete pinned
		// descriptor supplies supported fields; arbitrary unknown-only events
		// retain the native skip rule.
		return nil, false, nil
	}
	canonical, err := (protojson.MarshalOptions{Resolver: schemaTypes}).Marshal(m)
	if err != nil {
		return nil, false, err
	}
	var value protocol.Object
	if err = json.Unmarshal(canonical, &value); err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func object(value any) protocol.Object {
	if v, ok := value.(map[string]any); ok {
		return v
	}
	return nil
}
func array(value any) []any {
	if v, ok := value.([]any); ok {
		return v
	}
	return nil
}
func str(value any) string { v, _ := value.(string); return v }
func enumString(value any) string {
	if value == nil {
		return ""
	}
	if v, ok := value.(string); ok {
		return v
	}
	return strconv.FormatInt(number(value), 10)
}
func truth(value any) bool { v, _ := value.(bool); return v }
func number(value any) int64 {
	switch v := value.(type) {
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	return 0
}
func nonnegative(value any) int64 {
	n := number(value)
	if n < 0 {
		return 0
	}
	return n
}
