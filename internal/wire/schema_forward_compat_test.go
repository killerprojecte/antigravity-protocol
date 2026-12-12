package wire

import (
	"testing"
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
	voices, _ := array(capability["supportedVoices"])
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
