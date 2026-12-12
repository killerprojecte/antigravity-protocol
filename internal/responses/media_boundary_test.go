package responses

import (
	"errors"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// These inputs use the existing GenerateContent Part representation. They do
// not need an upload service, a local media fetch, or a bidirectional voice RPC.
func TestExistingMediaInputsRemainGenerateContentParts(t *testing.T) {
	tests := []struct {
		name  string
		input Object
		part  Object
	}{
		{"image_inline", Object{"type": "input_image", "image_url": "data:image/png;base64,AQID", "detail": "original"}, Object{"inlineData": Object{"mimeType": "image/png", "data": "AQID"}, "mediaResolution": Object{"level": "MEDIA_RESOLUTION_ULTRA_HIGH"}}},
		{"image_reference", Object{"type": "input_image", "image_url": "gs://fixture-bucket/image.webp"}, Object{"fileData": Object{"mimeType": "image/webp", "fileUri": "gs://fixture-bucket/image.webp"}}},
		{"file_inline", Object{"type": "input_file", "filename": "document.pdf", "file_data": "BAUG"}, Object{"inlineData": Object{"mimeType": "application/pdf", "data": "BAUG"}}},
		{"file_data_url", Object{"type": "input_file", "file_data": "data:text/plain;base64,SGVsbG8="}, Object{"inlineData": Object{"mimeType": "text/plain", "data": "SGVsbG8="}}},
		{"file_reference", Object{"type": "input_file", "file_url": "https://example.invalid/document.pdf"}, Object{"fileData": Object{"mimeType": "application/pdf", "fileUri": "https://example.invalid/document.pdf"}}},
		{"audio_mp3", Object{"type": "input_audio", "input_audio": Object{"format": "mp3", "data": "AQID"}}, Object{"inlineData": Object{"mimeType": "audio/mpeg", "data": "AQID"}}},
		{"audio_wav", Object{"type": "input_audio", "input_audio": Object{"format": "wav", "data": "BAUG"}}, Object{"inlineData": Object{"mimeType": "audio/wav", "data": "BAUG"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := Request{Model: testModel().ID, Input: []Object{{"role": "user", "content": []Object{tc.input}}}}
			converted, err := Convert(req, ConvertOptions{Model: testModel()})
			if err != nil {
				t.Fatal(err)
			}
			want := []Object{{"role": "user", "parts": []Object{tc.part}}}
			if !schemasEqual(converted.Native.Contents, want) {
				t.Fatalf("media was stripped or changed: got %#v want %#v", converted.Native.Contents, want)
			}
		})
	}
}

func TestUnsupportedMediaInputFailsBeforeInference(t *testing.T) {
	for _, input := range []Object{
		{"type": "input_image", "file_id": "file_openai"},
		{"type": "input_file", "file_id": "file_openai"},
		{"type": "input_audio", "input_audio": Object{"format": "pcm16", "data": "AQID"}},
		{"type": "input_video", "video_url": "https://example.invalid/video.mp4"},
		{"type": "audio", "data": "AQID"},
	} {
		req := Request{Model: testModel().ID, Input: []Object{{"role": "user", "content": []Object{input}}}}
		converted, err := Convert(req, ConvertOptions{Model: testModel()})
		var detail *Error
		if converted != nil || !errors.As(err, &detail) || detail.Code != "unsupported_parameter" || detail.Param == "" {
			t.Fatalf("unsupported media should return a parameter error, not a stripped request: %#v %v", input, err)
		}
	}
}

func TestUnsupportedMediaOutputFailsExplicitly(t *testing.T) {
	for _, part := range []Object{
		{"inlineData": Object{"mimeType": "audio/wav", "data": "AQID"}},
		{"inlineData": Object{"mimeType": "image/png", "data": "AQID"}},
		{"fileData": Object{"mimeType": "image/png", "fileUri": "gs://fixture-bucket/image.png"}},
	} {
		s := NewStream(testRequest(), StreamOptions{})
		err := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []Object{part}}}})
		var detail *protocol.Error
		if !errors.As(err, &detail) || detail.Status != 502 || detail.Code != "unsupported_upstream_part" {
			t.Fatalf("unsupported output media should be an explicit upstream error: %#v %v", part, err)
		}
	}
}
