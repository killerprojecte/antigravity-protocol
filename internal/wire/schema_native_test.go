package wire

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// This digest was produced from every exact RawDescriptor slice in the pinned
// official executable, not from the previous bundle plus handwritten fields.
const nativeCLIDescriptorSHA256 = "09d9cfc02af779f42f4550a807a475fcfdfa83ae879f58e608549a7805af451b"

func TestCLI167DescriptorProvenanceAndCompleteImports(t *testing.T) {
	digest := sha256.Sum256(descriptorBytes)
	if hex.EncodeToString(digest[:]) != nativeCLIDescriptorSHA256 {
		t.Fatalf("embedded descriptor set differs from the verified %s extraction", Version)
	}
	raw, err := os.ReadFile("schema/antigravity-" + Version + "-provenance.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Profile struct {
			Version string   `json:"cli_version"`
			SHA256  string   `json:"executable_sha256"`
			Roots   []string `json:"roots"`
		} `json:"profile"`
		FileCount int    `json:"file_count"`
		SHA256    string `json:"descriptor_set_sha256"`
		Files     []struct {
			Name        string `json:"name"`
			SHA256      string `json:"descriptor_sha256"`
			RawSHA256   string `json:"raw_sha256"`
			RawBytes    int    `json:"raw_bytes"`
			TypeBuilder struct {
				Length   int `json:"length"`
				Capacity int `json:"capacity"`
			} `json:"type_builder_slice"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Profile.Version != Version || manifest.Profile.SHA256 != "aecc6f5f38c7b8176a3b8ce4e5bf43f400a07a23d81cd892cb24cfcf73ab2eb6" || manifest.SHA256 != nativeCLIDescriptorSHA256 {
		t.Fatal("descriptor provenance does not identify the pinned official executable and bundle")
	}
	files := make(map[string]*descriptorpb.FileDescriptorProto)
	fileDigests := make(map[string]string)
	// Hash each serialized member directly so unknown Google descriptor options
	// are checked without depending on the Go library's serialization ordering.
	for remaining := descriptorBytes; len(remaining) > 0; {
		number, kind, consumed := protowire.ConsumeTag(remaining)
		if consumed < 0 || number != 1 || kind != protowire.BytesType {
			t.Fatal("unexpected FileDescriptorSet wire field")
		}
		remaining = remaining[consumed:]
		member, consumed := protowire.ConsumeBytes(remaining)
		if consumed < 0 {
			t.Fatal("truncated FileDescriptorSet member")
		}
		remaining = remaining[consumed:]
		file := new(descriptorpb.FileDescriptorProto)
		if err := proto.Unmarshal(member, file); err != nil {
			t.Fatal(err)
		}
		if _, duplicate := files[file.GetName()]; duplicate {
			t.Fatalf("duplicate descriptor %s", file.GetName())
		}
		files[file.GetName()] = file
		digest := sha256.Sum256(member)
		fileDigests[file.GetName()] = hex.EncodeToString(digest[:])
	}
	if len(files) != 179 || manifest.FileCount != len(files) || len(manifest.Files) != len(files) {
		t.Fatalf("incomplete native closure: files=%d manifest=%d entries=%d", len(files), manifest.FileCount, len(manifest.Files))
	}
	for _, source := range manifest.Files {
		if fileDigests[source.Name] != source.SHA256 || len(source.RawSHA256) != 64 || source.RawBytes <= 0 || source.TypeBuilder.Length != source.RawBytes || source.TypeBuilder.Capacity != source.RawBytes {
			t.Fatalf("invalid exact native slice provenance for %s", source.Name)
		}
	}
	visited := make(map[string]bool)
	var visit func(string)
	visit = func(name string) {
		if visited[name] {
			return
		}
		file, exists := files[name]
		if !exists {
			t.Fatalf("missing recursive native import %s", name)
		}
		visited[name] = true
		for _, dependency := range file.Dependency {
			visit(dependency)
		}
	}
	for _, root := range manifest.Profile.Roots {
		visit(root)
	}
	if len(visited) != len(files) {
		t.Fatal("bundle contains files outside the declared dependency closure")
	}
	if err := loadSchema(); err != nil {
		t.Fatalf("complete native descriptor closure cannot initialize: %v", err)
	}
}

func TestCLI130QuotaOverrideHasActualNativeFields(t *testing.T) {
	for _, test := range []struct {
		prefix string
		parent string
		number protoreflect.FieldNumber
	}{
		{controlPrefix, "UserTier", 16},
		{"google.gca.aicode.v1main.", "License", 4},
	} {
		t.Run(test.parent, func(t *testing.T) {
			override, err := message(test.prefix + "QuotaAccessOverride")
			if err != nil {
				t.Fatal(err)
			}
			fields := override.Descriptor().Fields()
			if fields.Len() != 2 {
				t.Fatalf("QuotaAccessOverride must be the original two-field message, got %d fields", fields.Len())
			}
			for i, name := range []protoreflect.Name{"label", "description"} {
				field := fields.ByName(name)
				if field == nil || field.Number() != protoreflect.FieldNumber(i+1) || field.Kind() != protoreflect.StringKind || field.IsList() {
					t.Fatalf("incorrect native QuotaAccessOverride.%s", name)
				}
			}
			parent, err := message(test.prefix + test.parent)
			if err != nil {
				t.Fatal(err)
			}
			field := parent.Descriptor().Fields().ByName("quota_access_override")
			if field == nil || field.Number() != test.number || field.Message().FullName() != override.Descriptor().FullName() {
				t.Fatal("quota override parent uses the wrong native message or field number")
			}
			body := protocol.Object{"quotaAccessOverride": protocol.Object{"label": "fixture-policy", "description": "Fixture quota policy"}}
			encoded, err := marshalMessage(test.prefix+test.parent, body, false)
			if err != nil {
				t.Fatalf("strict native encoder cannot encode real quota override fields: %v", err)
			}
			decoded, present, err := decodeMessage(test.prefix+test.parent, encoded)
			if err != nil || !present {
				t.Fatalf("native quota override did not survive decoding: present=%t err=%v", present, err)
			}
			got := object(decoded["quotaAccessOverride"])
			if got["label"] != "fixture-policy" || got["description"] != "Fixture quota policy" {
				t.Fatalf("native quota override fields were lost: %#v", decoded)
			}
			if _, err := marshalMessage(test.prefix+"QuotaAccessOverride", protocol.Object{"inventedPolicy": true}, false); err == nil {
				t.Fatal("strict request encoding accepted an invented quota override field")
			}
		})
	}
}

func TestCLI165VideoCatalogSeparateFromAgentModels(t *testing.T) {
	const name = controlPrefix + "FetchAvailableModelsResponse"
	catalog, present, err := decodeMessage(name, []byte(`{
		"models":{"chat":{},"video":{}},
		"agentModelSorts":[{"groups":[{"modelIds":["chat"]}]}],
		"video_generation_model_ids":["video","chat"]
	}`))
	if err != nil || !present {
		t.Fatalf("video catalog: present=%t err=%v", present, err)
	}
	ids := array(catalog["videoGenerationModelIds"])
	if len(ids) != 2 || ids[0] != "video" || ids[1] != "chat" {
		t.Fatalf("video model IDs lost or reordered: %v", ids)
	}
	if visible := nativeAgentModelIDs(catalog); !visible["chat"] || visible["video"] {
		t.Fatalf("video catalog changed agent model eligibility: %v", visible)
	}
}

func TestCLI165MediaAndVoiceDescriptorsAreSeparateServices(t *testing.T) {
	if err := loadSchema(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		service string
		method  protoreflect.Name
		input   protoreflect.FullName
		output  protoreflect.FullName
		bidi    bool
	}{
		{controlPrefix + "PredictionService", "UploadMedia", controlPrefix + "UploadMediaRequest", controlPrefix + "UploadMediaResponse", false},
		{controlPrefix + "PredictionService", "LookupMedia", controlPrefix + "LookupMediaRequest", controlPrefix + "LookupMediaResponse", false},
		{controlPrefix + "PredictionService", "GenerateVideo", controlPrefix + "GenerateVideoRequest", controlPrefix + "GenerateVideoOperation", false},
		{controlPrefix + "PredictionService", "GetVideoOperation", controlPrefix + "GetVideoOperationRequest", controlPrefix + "GenerateVideoOperation", false},
		{controlPrefix + "PredictionService", "DownloadVideo", controlPrefix + "DownloadVideoRequest", controlPrefix + "DownloadVideoResponse", false},
		{"google.cloud.businessaicode.v1main.PredictionService", "BidiGenerateContent", "google.cloud.businessaicode.v1main.BidiGenerateContentRequest", "google.cloud.businessaicode.v1main.BidiGenerateContentResponse", true},
		{"google.gca.aicode.v1main.PredictionService", "BidiGenerateContent", "google.gca.aicode.v1main.BidiGenerateContentClientMessage", "google.gca.aicode.v1main.BidiGenerateContentServerMessage", true},
	} {
		descriptor, err := schemaFiles.FindDescriptorByName(protoreflect.FullName(test.service))
		if err != nil {
			t.Fatal(err)
		}
		service, ok := descriptor.(protoreflect.ServiceDescriptor)
		if !ok {
			t.Fatalf("%s is not a service", test.service)
		}
		method := service.Methods().ByName(test.method)
		if method == nil || method.Input().FullName() != test.input || method.Output().FullName() != test.output || method.IsStreamingClient() != test.bidi || method.IsStreamingServer() != test.bidi {
			t.Fatalf("incorrect native RPC descriptor %s.%s", test.service, test.method)
		}
	}
	encoded, err := marshalMessage(controlPrefix+"LookupMediaRequest", protocol.Object{"sha256": "fixture-hash", "sizeBytes": "123", "mimeType": "image/png", "project": "fixture-project"}, false)
	if err != nil {
		t.Fatalf("actual new media request fields cannot be encoded: %v", err)
	}
	if got := decode(t, encoded); got["sizeBytes"] != "123" || got["sha256"] != "fixture-hash" {
		t.Fatalf("native media int64/presence semantics changed: %#v", got)
	}
	// Adding reflection for a new RPC must not make its fields valid on the
	// existing inference endpoint or silently route a Responses input elsewhere.
	if _, err := marshalMessage(ccpaRequest, protocol.Object{"sha256": "fixture-hash"}, false); err == nil {
		t.Fatal("media upload fields incorrectly accepted as a GenerateContentRequest")
	}
}
