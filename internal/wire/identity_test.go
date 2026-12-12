package wire

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestNativeUserAgentMatchesReleasedCLI(t *testing.T) {
	data, err := os.ReadFile("testdata/native-user-agent-1.5.30.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Version  string `json:"native_version"`
		BuildCL  string `json:"native_build_cl"`
		Platform struct {
			GOOS   string `json:"goos"`
			GOARCH string `json:"goarch"`
		} `json:"platform"`
		UserAgent string `json:"inference_user_agent"`
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if Version != fixture.Version || BuildCL != fixture.BuildCL {
		t.Fatal("native release version and build CL must match the captured executable")
	}
	if runtime.GOOS != fixture.Platform.GOOS || runtime.GOARCH != fixture.Platform.GOARCH {
		t.Skip("the captured original executable is Linux/amd64")
	}
	// The native binary embeds the target constants. Changing these environment
	// variables at runtime must not change an already built client's identity.
	t.Setenv("GOOS", "other-os")
	t.Setenv("GOARCH", "other-arch")
	for _, track := range []string{"consumer", ""} {
		if got := nativeUserAgent(track); got != fixture.UserAgent {
			t.Fatalf("native CLI User-Agent mismatch: got %q, want %q", got, fixture.UserAgent)
		}
	}
	// Account-Track uses "business" for unified GCP, while the native UA uses
	// the authentication provider's "gcp" method.
	wantGCP := strings.Replace(fixture.UserAgent, "auth_method=consumer", "auth_method=gcp", 1)
	if got := nativeUserAgent("gcp"); got != wantGCP {
		t.Fatalf("GCP auth-method mismatch: got %q, want %q", got, wantGCP)
	}
}
