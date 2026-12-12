package wire

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestDecodeMessagePreservesAdditiveModelCatalogFields(t *testing.T) {
	raw := []byte(`{
		"models": {
			"fixture-model": {
				"displayName": "Fixture",
				"supportsThinking": true,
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
	capability := object(detail["newMusicCapability"])
	if capability["kind"] != "tts" {
		t.Fatalf("unknown nested model capability was dropped: %#v", detail)
	}
	voices := array(capability["supportedVoices"])
	if len(voices) != 2 || voices[0] != "voice-a" {
		t.Fatalf("unknown repeated capability field was not retained: %#v", capability)
	}
	if got["newCatalogGeneration"] != "1.5.30" {
		t.Fatalf("unknown top-level catalog field was dropped: %#v", got)
	}
}

func TestDecodeMessagePreservesUnknownOnlyControlResponse(t *testing.T) {
	raw := []byte(`{"featureControls":{"localAgentsDisabled":true}}`)
	got, ok, err := decodeMessage(controlPrefix+"AdminControls", raw)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("unknown-only 1.5.30 control response was treated as empty")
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
		t.Fatal("business AICode Model.Feature is not an enum")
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
	decoded, ok, err := decodeMessage("google.gca.aicode.v1main.License", []byte(`{"quotaAccessOverride":{"futureEntitlement":"enabled"}}`))
	if err != nil || !ok {
		t.Fatalf("1.5.30 AICode quota override did not decode: ok=%t err=%v", ok, err)
	}
	if object(decoded["quotaAccessOverride"])["futureEntitlement"] != "enabled" {
		t.Fatalf("AICode quota override extension was not preserved: %#v", decoded)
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
	quota, ok, err := decodeMessage(controlPrefix+"UserTier", []byte(`{"quotaAccessOverride":{"futurePolicy":"allow","limits":{"images":3}}}`))
	if err != nil || !ok {
		t.Fatalf("1.5.30 quota override did not decode: ok=%t err=%v", ok, err)
	}
	override := object(quota["quotaAccessOverride"])
	if override["futurePolicy"] != "allow" || object(override["limits"])["images"] != float64(3) {
		t.Fatalf("unknown quota override fields were not preserved: %#v", override)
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
