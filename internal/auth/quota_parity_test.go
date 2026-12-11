package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestImportedQuotaProvenanceAndConsumerRefresh(t *testing.T) {
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"refreshed","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer tokenServer.Close()
	m, e := OpenManager(t.TempDir(), Options{Now: func() time.Time { return now }, TokenURL: tokenServer.URL, HTTPClient: tokenServer.Client()})
	if e != nil {
		t.Fatal(e)
	}
	a, e := m.Import(context.Background(), strings.NewReader(`{"id_token_email":"quota-fixture@example.test","project_id":"native-import-project","token":{"access_token":"old","refresh_token":"fixture-refresh","expiry":"2026-12-11T01:00:00Z"}}`), true)
	if e != nil {
		t.Fatal(e)
	}
	credentials, e := m.Credentials(a.ID)
	if e != nil {
		t.Fatal(e)
	}
	identity := credentials.Identity()
	if identity.QuotaProject != "native-import-project" {
		t.Fatal("native import provenance missing")
	}
	identity.ProjectID = "discovered-body-project"
	identity.QuotaProject = "not-a-header-source"
	if e = credentials.UpdateIdentity(context.Background(), identity); e != nil {
		t.Fatal(e)
	}
	if got := credentials.Identity(); got.ProjectID != "discovered-body-project" || got.QuotaProject != "native-import-project" {
		t.Fatalf("discovery altered quota provenance: %#v", got)
	}
	now = now.Add(2 * time.Hour)
	if _, e = credentials.Token(context.Background()); e != nil {
		t.Fatal(e)
	}
	if got := credentials.Identity(); got.ProjectID != "" || got.QuotaProject != "" {
		t.Fatalf("consumer refresh did not clear persisted project: %#v", got)
	}
	identity = credentials.Identity()
	identity.ProjectID = "another-discovered-project"
	if e = credentials.UpdateIdentity(context.Background(), identity); e != nil {
		t.Fatal(e)
	}
	if got := credentials.Identity().QuotaProject; got != "" {
		t.Fatalf("body project promoted to quota header: %q", got)
	}
}
