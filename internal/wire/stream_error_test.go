package wire

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// CLI 1.5.31 reports a stream reset after delivering complete SSE frames,
// without trying to decode the unfinished trailing frame as a JSON response.
func TestSSEReadErrorKeepsCompletedFrames(t *testing.T) {
	reset := errors.New("fixture connection reset")
	for _, route := range []string{"ccpa", "aicode"} {
		for _, trailing := range []string{`data: {"partial":`, `data: {"unterminated":true}` + "\n"} {
			t.Run(route+"/"+trailing, func(t *testing.T) {
				input := io.MultiReader(strings.NewReader("data: {\"complete\":true}\n\n"+trailing), iotest.ErrReader(reset))
				var frames []string
				err := scanSSE(input, route, func(data []byte) error {
					frames = append(frames, string(data))
					return nil
				})
				if !errors.Is(err, reset) {
					t.Fatalf("transport failure was replaced or lost: %v", err)
				}
				if len(frames) != 1 || frames[0] != `{"complete":true}` {
					t.Fatalf("completed frame was lost or trailing frame was emitted: %q", frames)
				}
			})
		}
	}
}
