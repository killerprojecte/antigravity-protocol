package wire

import (
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

// The 1.5.31 AICode schema gained Part.mediaResolution. Exercise the complete
// Responses-to-wire path so a route adapter cannot silently remove image detail.
func TestImageDetailReachesBothNativeRoutes(t *testing.T) {
	for _, route := range []string{"ccpa", "aicode"} {
		for _, tc := range []struct{ detail, level string }{
			{"auto", ""},
			{"low", "MEDIA_RESOLUTION_LOW"},
			{"high", "MEDIA_RESOLUTION_HIGH"},
			{"original", "MEDIA_RESOLUTION_ULTRA_HIGH"},
		} {
			t.Run(route+"/"+tc.detail, func(t *testing.T) {
				converted, err := responses.Convert(responses.Request{
					Model: testModel().ID,
					Input: []protocol.Object{{"role": "user", "content": []protocol.Object{{
						"type": "input_image", "image_url": "data:image/png;base64,AQID", "detail": tc.detail,
					}}}},
				}, responses.ConvertOptions{Model: testModel()})
				if err != nil {
					t.Fatal(err)
				}
				client := NewClient(credentials(), Options{Route: route})
				defer client.Close()
				raw, err := client.buildRequest(converted.Native, "")
				if err != nil {
					t.Fatal(err)
				}
				request := decode(t, raw)
				if route == "ccpa" {
					request = object(request["request"])
				}
				parts := array(object(array(request["contents"])[0])["parts"])
				part := object(parts[0])
				if got := str(object(part["mediaResolution"])["level"]); got != tc.level {
					t.Fatalf("image detail changed during wire encoding: got %q, want %q", got, tc.level)
				}
				if inline := object(part["inlineData"]); inline["mimeType"] != "image/png" || inline["data"] != "AQID" {
					t.Fatalf("image content changed during wire encoding: %#v", inline)
				}
			})
		}
	}
}
