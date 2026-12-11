package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvironmentAndRemoteBinding(t *testing.T) {
	t.Setenv("AGP_API_KEY", "fixture-api-key-12345")
	t.Setenv("AGP_LISTEN", "0.0.0.0:8787")
	t.Setenv("AGY_GZIP_REQUEST_MIN_BYTES", " -20 ")
	c, e := Load("")
	if e != nil {
		t.Fatal(e)
	}
	if e = c.Validate(); e != nil {
		t.Fatal(e)
	}
	if c.GzipMinBytes != 0 {
		t.Fatal("negative threshold was not disabled")
	}
	c.APIKey = ""
	if e = c.Validate(); e == nil {
		t.Fatal("remote unauthenticated bind accepted")
	}
}
func TestUnknownAndConcatenatedConfig(t *testing.T) {
	for _, body := range []string{`{"lissten":"127.0.0.1:80"}`, `{} {}`} {
		p := filepath.Join(t.TempDir(), "config.json")
		if e := os.WriteFile(p, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := Load(p); e == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}
func TestEndpointValidation(t *testing.T) {
	for _, endpoint := range []string{"http://example.com", "https://user:pass@example.com", "https://example.com?token=value"} {
		c := Defaults()
		c.CloudCodeURL = endpoint
		if e := c.Validate(); e == nil {
			t.Fatal("unsafe endpoint", endpoint)
		}
	}
	c := Defaults()
	c.CloudCodeURL = "http://127.0.0.1:9876"
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
}
