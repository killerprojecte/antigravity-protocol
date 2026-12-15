package wire

import (
	"reflect"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestCLI131AICodeMediaFieldsRoundTrip(t *testing.T) {
	for _, test := range []struct {
		name string
		kind string
		json string
	}{
		{
			name: "document",
			kind: "Part",
			json: `{"fileData":{"mimeType":"application/pdf","fileUri":"gs://fixture/report.pdf","displayName":"report.pdf"},"documentMetadata":{"startPage":0,"endPage":3,"contentLayers":["PAGE_TEXT"]},"mediaResolution":{"level":"MEDIA_RESOLUTION_HIGH"},"mediaProcessing":"STATIC"}`,
		},
		{
			name: "audio",
			kind: "Part",
			json: `{"inlineData":{"mimeType":"audio/wav","data":"AQID","displayName":"clip.wav"},"audioMetadata":{"startOffset":"0s","endOffset":"1s"}}`,
		},
		{
			name: "function-response",
			kind: "FunctionResponsePart",
			json: `{"fileData":{"mimeType":"text/csv","fileUri":"gs://fixture/table.csv","displayName":"table.csv"},"spreadsheetMetadata":{"sheetIndex":0,"visibleCells":"A1:B2","contentLayers":["DATA","FORMULAS"]},"mediaResolution":{"level":"MEDIA_RESOLUTION_HIGH"},"mediaProcessing":"AGENTIC"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			name := "google.gca.aicode.v1main." + test.kind
			want := decode(t, []byte(test.json))
			encoded, err := marshalMessage(name, want, false)
			if err != nil {
				t.Fatalf("1.5.31 media fields rejected by strict encoding: %v", err)
			}
			got, present, err := decodeMessage(name, encoded)
			if err != nil || !present || !reflect.DeepEqual(got, want) {
				t.Fatalf("1.5.31 media metadata or optional zero presence was lost: got=%#v present=%t err=%v", got, present, err)
			}
		})
	}
	for _, kind := range []string{"Part", "FunctionResponsePart"} {
		_, err := marshalMessage("google.gca.aicode.v1main."+kind, protocol.Object{
			"audioMetadata":    protocol.Object{},
			"documentMetadata": protocol.Object{},
		}, false)
		if err == nil {
			t.Fatalf("%s accepted conflicting members of the native metadata oneof", kind)
		}
	}
}

func TestCLI131LiveVoiceControlIsRetained(t *testing.T) {
	for _, prefix := range []string{controlPrefix, "google.cloud.businessaicode.v1beta."} {
		got, present, err := decodeMessage(prefix+"AdminControls", []byte(`{"featureControls":{"liveVoiceEnabled":true}}`))
		if err != nil || !present || object(got["featureControls"])["liveVoiceEnabled"] != true {
			t.Fatalf("1.5.31 live voice policy was discarded: got=%#v present=%t err=%v", got, present, err)
		}
	}
}
