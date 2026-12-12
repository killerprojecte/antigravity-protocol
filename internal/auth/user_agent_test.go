package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestOAuthAndUserInfoKeepNativeGoUserAgent(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		// Captured from both endpoints of the original CLI 1.5.30 login flow.
		if got := r.Header.Get("User-Agent"); got != "Go-http-client/1.1" {
			t.Errorf("%s User-Agent = %q, want the separate native OAuth identity", r.URL.Path, got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			fmt.Fprint(w, `{"access_token":"fixture-access","token_type":"Bearer","expires_in":3600}`)
		case "/userinfo":
			fmt.Fprint(w, `{"email":"fixture@example.invalid","id":"fixture-user"}`)
		default:
			t.Errorf("unexpected OAuth path %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	manager := mustManager(t, t.TempDir(), Options{TokenURL: server.URL + "/token", UserInfoURL: server.URL + "/userinfo", HTTPClient: server.Client()})
	token, err := manager.tokenRequest(context.Background(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"fixture-refresh"}})
	if err != nil {
		t.Fatal(err)
	}
	if info := manager.userInfo(context.Background(), token); info.Email != "fixture@example.invalid" {
		t.Fatal("userinfo fixture was not consumed")
	}
	if len(paths) != 2 || paths[0] != "/token" || paths[1] != "/userinfo" {
		t.Fatalf("both OAuth requests must be exercised, got %v", paths)
	}
}
