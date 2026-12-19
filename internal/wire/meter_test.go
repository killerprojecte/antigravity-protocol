package wire

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSearchUsageFollowsRouteAndWritePresence(t *testing.T) {
	for _, tc := range []struct {
		route, version, wantModel string
		known                     bool
	}{
		{"ccpa", "search-version", "search-model", true},
		{"aicode", "search-version", "search-version", false},
		{"aicode", "", aicodeExperience, false},
	} {
		t.Run(tc.route+"/"+tc.version, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data := fmt.Sprintf(`{"modelVersion":%q,"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":4,"cacheWriteTokensDetails":[{"tokenCount":0}]}}`, tc.version)
				if tc.route == "ccpa" {
					data = `{"response":` + data + `}`
				}
				fmt.Fprint(w, data)
			}))
			defer s.Close()
			c := staticClient(s.URL, nil)
			defer c.Close()
			c.opts.Route, c.opts.AICodeURL, c.webSearchModel = tc.route, s.URL, "search-model"
			var logs bytes.Buffer
			ctx := WithRequestLogger(t.Context(), slog.New(slog.NewJSONHandler(&logs, nil)))
			chunk, err := c.SearchWeb(ctx, "private query")
			if err != nil || chunk.RoutedModel != tc.wantModel || chunk.Usage == nil || chunk.Usage.InputTokens != 10 || chunk.Usage.CachedTokens != 4 {
				t.Fatalf("chunk=%+v err=%v", chunk, err)
			}
			write := chunk.Usage.CacheWriteTokens
			entry := decode(t, logs.Bytes())
			logged, present := entry["cache_write_tokens"]
			if (write != nil) != tc.known || (write != nil && *write != 0) || present != tc.known || (present && logged != float64(0)) || entry["cache_read_tokens"] != float64(4) {
				t.Fatalf("usage=%+v log=%v", chunk.Usage, entry)
			}
		})
	}
}
