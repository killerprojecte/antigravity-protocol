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
//go:embed schema/antigravity-1.5.28-descriptors.pb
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
		if schemaErr = applyCLI130DescriptorAdditions(set); schemaErr != nil {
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

// applyCLI130DescriptorAdditions adds the verified additive CCPA control/catalog
// fields introduced in CLI 1.5.30. The inference GenerateContent message
// definitions are unchanged in the audited common text/function path.
func applyCLI130DescriptorAdditions(set *descriptorpb.FileDescriptorSet) error {
	var onboarding, modelConfigs, aicodeManagement *descriptorpb.FileDescriptorProto
	for _, file := range set.File {
		if file.GetPackage() != "google.internal.cloud.code.v1internal" {
			continue
		}
		switch file.GetName() {
		case "google/internal/cloud/code/v1internal/onboarding.proto":
			onboarding = file
		case "google/internal/cloud/code/v1internal/model_configs.proto":
			modelConfigs = file
		}
		if file.GetPackage() == "google.gca.aicode.v1main" && file.GetName() == "google/gca/aicode/v1main/management_service.proto" {
			aicodeManagement = file
		}
	}
	if onboarding == nil || modelConfigs == nil || aicodeManagement == nil {
		return fmt.Errorf("1.5.30 descriptor patch requires onboarding.proto, model_configs.proto, and AICode management_service.proto")
	}
	admin := findDescriptorMessage(onboarding.MessageType, "AdminControls")
	if admin == nil {
		return fmt.Errorf("1.5.30 descriptor patch cannot find AdminControls")
	}
	featureControls := findDescriptorMessage(admin.NestedType, "FeatureControls")
	if featureControls == nil {
		return fmt.Errorf("1.5.30 descriptor patch cannot find AdminControls.FeatureControls")
	}
	addDescriptorField(featureControls, "local_agents_disabled", 5, descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL, descriptorpb.FieldDescriptorProto_TYPE_BOOL, "localAgentsDisabled")

	// 1.5.30 introduced QuotaAccessOverride and UserTier.quota_access_override.
	// Its nested fields are retained from raw ProtoJSON by mergeResponseJSON;
	// the placeholder message here preserves typed message presence without
	// guessing fields that are not needed by the inference gateway.
	quotaOverride := findDescriptorMessage(onboarding.MessageType, "QuotaAccessOverride")
	if quotaOverride == nil {
		quotaOverride = &descriptorpb.DescriptorProto{Name: proto.String("QuotaAccessOverride")}
		onboarding.MessageType = append(onboarding.MessageType, quotaOverride)
	}
	userTier := findDescriptorMessage(onboarding.MessageType, "UserTier")
	if userTier == nil {
		return fmt.Errorf("1.5.30 descriptor patch cannot find UserTier")
	}
	addMessageDescriptorField(userTier, "quota_access_override", 16, "google.internal.cloud.code.v1internal.QuotaAccessOverride", "quotaAccessOverride")

	// AICode License received the corresponding quota override in 1.5.30.
	aicodeQuotaOverride := findDescriptorMessage(aicodeManagement.MessageType, "QuotaAccessOverride")
	if aicodeQuotaOverride == nil {
		aicodeQuotaOverride = &descriptorpb.DescriptorProto{Name: proto.String("QuotaAccessOverride")}
		aicodeManagement.MessageType = append(aicodeManagement.MessageType, aicodeQuotaOverride)
	}
	license := findDescriptorMessage(aicodeManagement.MessageType, "License")
	if license == nil {
		return fmt.Errorf("1.5.30 descriptor patch cannot find AICode License")
	}
	addMessageDescriptorField(license, "quota_access_override", 4, "google.gca.aicode.v1main.QuotaAccessOverride", "quotaAccessOverride")

	available := findDescriptorMessage(modelConfigs.MessageType, "FetchAvailableModelsResponse")
	if available == nil {
		return fmt.Errorf("1.5.30 descriptor patch cannot find FetchAvailableModelsResponse")
	}
	addDescriptorField(available, "music_generation_model_ids", 17, descriptorpb.FieldDescriptorProto_LABEL_REPEATED, descriptorpb.FieldDescriptorProto_TYPE_STRING, "musicGenerationModelIds")
	addDescriptorField(available, "tts_model_ids", 18, descriptorpb.FieldDescriptorProto_LABEL_REPEATED, descriptorpb.FieldDescriptorProto_TYPE_STRING, "ttsModelIds")

	// The AICode model feature enum gained value 15 in 1.5.30.
	fetchConfig := findDescriptorMessage(aicodeManagement.MessageType, "FetchConfigResponse")
	if fetchConfig == nil {
		return fmt.Errorf("1.5.30 descriptor patch cannot find AICode FetchConfigResponse")
	}
	model := findDescriptorMessage(fetchConfig.NestedType, "Model")
	if model == nil {
		return fmt.Errorf("1.5.30 descriptor patch cannot find AICode FetchConfigResponse.Model")
	}
	for _, enum := range model.EnumType {
		if enum.GetName() == "Feature" {
			addDescriptorEnumValue(enum, "MID_CONVERSATION_DEVELOPER_INSTRUCTIONS", 15)
		}
	}
	// The business AICode catalog has the same new feature in its Model enum.
	for _, file := range set.File {
		if file.GetPackage() != "google.cloud.businessaicode.v1main" {
			continue
		}
		businessModel := findDescriptorMessage(file.MessageType, "Model")
		if businessModel == nil {
			continue
		}
		for _, enum := range businessModel.EnumType {
			if enum.GetName() == "Feature" {
				addDescriptorEnumValue(enum, "MID_CONVERSATION_DEVELOPER_INSTRUCTIONS", 15)
			}
		}
	}
	return nil
}

func addMessageDescriptorField(message *descriptorpb.DescriptorProto, name string, number int32, typeName string, jsonName string) {
	for _, field := range message.Field {
		if field.GetNumber() == number || field.GetName() == name {
			return
		}
	}
	message.Field = append(message.Field, &descriptorpb.FieldDescriptorProto{
		Name:     proto.String(name),
		Number:   proto.Int32(number),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
		TypeName: proto.String("." + typeName),
		JsonName: proto.String(jsonName),
	})
}

func addDescriptorEnumValue(enum *descriptorpb.EnumDescriptorProto, name string, number int32) {
	for _, value := range enum.Value {
		if value.GetName() == name || value.GetNumber() == number {
			return
		}
	}
	enum.Value = append(enum.Value, &descriptorpb.EnumValueDescriptorProto{
		Name:   proto.String(name),
		Number: proto.Int32(number),
	})
}

func findDescriptorMessage(messages []*descriptorpb.DescriptorProto, name string) *descriptorpb.DescriptorProto {
	for _, message := range messages {
		if message.GetName() == name {
			return message
		}
	}
	return nil
}

func addDescriptorField(message *descriptorpb.DescriptorProto, name string, number int32, label descriptorpb.FieldDescriptorProto_Label, fieldType descriptorpb.FieldDescriptorProto_Type, jsonName string) {
	for _, field := range message.Field {
		if field.GetNumber() == number || field.GetName() == name {
			return
		}
	}
	message.Field = append(message.Field, &descriptorpb.FieldDescriptorProto{
		Name:     proto.String(name),
		Number:   proto.Int32(number),
		Label:    label.Enum(),
		Type:     fieldType.Enum(),
		JsonName: proto.String(jsonName),
	})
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
	// Keep the server's JSON alongside the descriptor-normalized projection.
	// This lets a 1.5.28 descriptor base safely carry additive 1.5.30 response
	// fields (for example new model capabilities) without silently deleting
	// them from the catalog or control-plane state.
	var original any
	if err = json.Unmarshal(raw, &original); err != nil {
		return nil, false, fmt.Errorf("invalid native %s response JSON: %w", name, err)
	}
	if err = (protojson.UnmarshalOptions{DiscardUnknown: true, Resolver: schemaTypes}).Unmarshal(raw, m); err != nil {
		return nil, false, fmt.Errorf("invalid native %s response: %w", name, err)
	}
	if proto.Size(m) == 0 {
		// Unknown/empty SSE payloads are not model responses. Additive 1.5.30
		// fields that matter to this gateway are patched into the descriptor
		// above; arbitrary unknown-only events must retain the native skip rule.
		return nil, false, nil
	}
	canonical, err := (protojson.MarshalOptions{Resolver: schemaTypes}).Marshal(m)
	if err != nil {
		return nil, false, err
	}
	var normalized any
	if err = json.Unmarshal(canonical, &normalized); err != nil {
		return nil, false, err
	}
	merged := mergeResponseJSON(original, normalized)
	object, ok := merged.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("native %s response is not a JSON object", name)
	}
	return protocol.Object(object), true, nil
}

// mergeResponseJSON prefers descriptor-normalized values for known fields but
// recursively retains keys unknown to the pinned descriptor set. It is used
// only for server responses; request serialization remains strict.
func mergeResponseJSON(original, normalized any) any {
	switch raw := original.(type) {
	case map[string]any:
		canonical, _ := normalized.(map[string]any)
		out := make(map[string]any, len(raw)+len(canonical))
		for key, value := range raw {
			if known, ok := canonical[key]; ok {
				out[key] = mergeResponseJSON(value, known)
			} else {
				out[key] = value
			}
		}
		for key, value := range canonical {
			if _, exists := out[key]; !exists {
				out[key] = value
			}
		}
		return out
	case []any:
		canonical, _ := normalized.([]any)
		out := make([]any, 0, max(len(raw), len(canonical)))
		for i, value := range raw {
			if i < len(canonical) {
				out = append(out, mergeResponseJSON(value, canonical[i]))
			} else {
				out = append(out, value)
			}
		}
		if len(canonical) > len(raw) {
			out = append(out, canonical[len(raw):]...)
		}
		return out
	default:
		if normalized != nil {
			return normalized
		}
		return original
	}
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
