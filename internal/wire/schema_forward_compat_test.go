package wire

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestDecodeMessageCanonicalizesAliasesAndOmitsKnownDefaults(t *testing.T) {
	got, present, err := decodeMessage(controlPrefix+"ModelDetails", []byte(`{
		"display_name":"Fixture",
		"supports_thinking":false,
		"supportsKvBlocks":false,
		"supportsImages":false,
		"unknownFeature":"ignored"
	}`))
	if err != nil || !present {
		t.Fatalf("native model did not decode: present=%t err=%v", present, err)
	}
	if got["displayName"] != "Fixture" || len(got) != 1 {
		t.Fatalf("native ProtoJSON defaults/aliases were reintroduced: %#v", got)
	}
}

func TestDecodeMessageDoesNotReintroduceUnknownParts(t *testing.T) {
	const part = "google.cloud.aiplatform.master.Part"
	got, present, err := decodeMessage(part, []byte(`{"text":"fixture","unsupportedPayload":{"data":"unexpected"}}`))
	if err != nil || !present || got["text"] != "fixture" || len(got) != 1 {
		t.Fatalf("unknown Part field escaped native normalization: got=%#v present=%t err=%v", got, present, err)
	}
	got, present, err = decodeMessage(part, []byte(`{"unsupportedPayload":{"data":"unexpected"}}`))
	if err != nil || present || got != nil {
		t.Fatalf("unknown-only payload did not retain the native skip rule: got=%#v present=%t err=%v", got, present, err)
	}
}

func TestDecodeMessageDiscardsUnknownModelCatalogFields(t *testing.T) {
	raw := []byte(`{
		"models": {
			"fixture-model": {
				"displayName": "Fixture",
				"supportsThinking": true,
				"supports_kv_blocks": true,
				"newMusicCapability": {
					"kind": "tts",
					"supportedVoices": ["voice-a", "voice-b"]
				}
			}
		},
		"newCatalogGeneration": "1.5.30"
	}`)
	got, ok, err := decodeMessage(controlPrefix+"FetchAvailableModelsResponse", raw)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("non-empty forward-compatible model catalog was treated as empty")
	}
	models := object(got["models"])
	detail := object(models["fixture-model"])
	if detail["displayName"] != "Fixture" || detail["supportsThinking"] != true {
		t.Fatalf("known native model fields were lost: %#v", detail)
	}
	if modelFromNativeDetails("fixture-model", detail).Raw["supportsKvBlocks"] != true {
		t.Fatal("1.6.4 KV block capability lost during model discovery")
	}
	if _, retained := detail["newMusicCapability"]; retained {
		t.Fatalf("unknown nested model field was merged back into native JSON: %#v", detail)
	}
	if _, retained := got["newCatalogGeneration"]; retained {
		t.Fatalf("unknown top-level model field was merged back into native JSON: %#v", got)
	}
}

func TestDecodeMessageRetainsCLI130ControlFields(t *testing.T) {
	raw := []byte(`{"featureControls":{"localAgentsDisabled":true}}`)
	got, ok, err := decodeMessage(controlPrefix+"AdminControls", raw)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("known 1.5.30 control response was treated as empty")
	}
	controls := object(got["featureControls"])
	if controls["localAgentsDisabled"] != true {
		t.Fatalf("new control field was dropped: %#v", got)
	}
}

func TestCLI130MidConversationDeveloperInstructionFeature(t *testing.T) {
	if err := loadSchema(); err != nil {
		t.Fatal(err)
	}
	descriptor, err := schemaFiles.FindDescriptorByName(protoreflect.FullName("google.gca.aicode.v1main.FetchConfigResponse.Model.Feature"))
	if err != nil {
		t.Fatal(err)
	}
	feature, ok := descriptor.(protoreflect.EnumDescriptor)
	if !ok {
		t.Fatal("AICode Model.Feature is not an enum")
	}
	value := feature.Values().ByName("MID_CONVERSATION_DEVELOPER_INSTRUCTIONS")
	if value == nil || value.Number() != 15 {
		t.Fatalf("1.5.30 AICode model feature enum missing or incorrect: %v", value)
	}
	businessFeatureDescriptor, err := schemaFiles.FindDescriptorByName(protoreflect.FullName("google.cloud.businessaicode.v1main.Model.Feature"))
	if err != nil {
		t.Fatal(err)
	}
	businessFeature, ok := businessFeatureDescriptor.(protoreflect.EnumDescriptor)
	if !ok {
		t.Fatal("business AICode Model.Feature is not an enum")
	}
	businessValue := businessFeature.Values().ByName("MID_CONVERSATION_DEVELOPER_INSTRUCTIONS")
	if businessValue == nil || businessValue.Number() != 15 {
		t.Fatalf("1.5.30 business AICode model feature enum missing or incorrect: %v", businessValue)
	}
	license, err := message("google.gca.aicode.v1main.License")
	if err != nil {
		t.Fatal(err)
	}
	if license.Descriptor().Fields().ByName("quota_access_override") == nil {
		t.Fatal("1.5.30 AICode License.quota_access_override descriptor field is missing")
	}
	decoded, ok, err := decodeMessage("google.gca.aicode.v1main.License", []byte(`{"quotaAccessOverride":{"label":"fixture","description":"Fixture policy","futureEntitlement":"enabled"}}`))
	if err != nil || !ok {
		t.Fatalf("1.5.30 AICode quota override did not decode: ok=%t err=%v", ok, err)
	}
	override := object(decoded["quotaAccessOverride"])
	if override["label"] != "fixture" || override["description"] != "Fixture policy" || override["futureEntitlement"] != nil {
		t.Fatalf("AICode quota override did not use the exact native fields: %#v", decoded)
	}
}

func TestCLI130VerifiedDescriptorAdditions(t *testing.T) {
	if err := loadSchema(); err != nil {
		t.Fatal(err)
	}
	featureDescriptor, err := schemaFiles.FindDescriptorByName(protoreflect.FullName(controlPrefix + "AdminControls.FeatureControls"))
	if err != nil {
		t.Fatal(err)
	}
	featureMessage, ok := featureDescriptor.(protoreflect.MessageDescriptor)
	if !ok || featureMessage.Fields().ByName("local_agents_disabled") == nil {
		t.Fatal("1.5.30 local_agents_disabled descriptor field is missing")
	}
	userTier, err := message(controlPrefix + "UserTier")
	if err != nil {
		t.Fatal(err)
	}
	if userTier.Descriptor().Fields().ByName("quota_access_override") == nil {
		t.Fatal("1.5.30 UserTier.quota_access_override descriptor field is missing")
	}
	quota, ok, err := decodeMessage(controlPrefix+"UserTier", []byte(`{"quotaAccessOverride":{"label":"fixture","description":"Fixture policy","futurePolicy":"allow","limits":{"images":3}}}`))
	if err != nil || !ok {
		t.Fatalf("1.5.30 quota override did not decode: ok=%t err=%v", ok, err)
	}
	override := object(quota["quotaAccessOverride"])
	if override["label"] != "fixture" || override["description"] != "Fixture policy" || override["futurePolicy"] != nil || override["limits"] != nil {
		t.Fatalf("quota override did not use the exact native fields: %#v", override)
	}
	models, err := message(controlPrefix + "FetchAvailableModelsResponse")
	if err != nil {
		t.Fatal(err)
	}
	fields := models.Descriptor().Fields()
	for _, name := range []protoreflect.Name{"music_generation_model_ids", "tts_model_ids"} {
		if fields.ByName(name) == nil {
			t.Fatalf("1.5.30 model catalog field %q is missing", name)
		}
	}
	decoded, ok, err := decodeMessage(controlPrefix+"FetchAvailableModelsResponse", []byte(`{"musicGenerationModelIds":["music-fixture"],"ttsModelIds":["tts-fixture"]}`))
	if err != nil || !ok {
		t.Fatalf("1.5.30 model catalog fields did not decode: ok=%t err=%v", ok, err)
	}
	music := array(decoded["musicGenerationModelIds"])
	tts := array(decoded["ttsModelIds"])
	if len(music) != 1 || music[0] != "music-fixture" || len(tts) != 1 || tts[0] != "tts-fixture" {
		t.Fatalf("1.5.30 model catalog fields were not retained: %#v", decoded)
	}
}
