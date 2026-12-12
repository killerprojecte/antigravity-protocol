package gateway

import (
	"context"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

func TestCommitSessionIdentityResolvesPortableParentAndRootSessionIDs(t *testing.T) {
	g := newTestServer(t, &mockBackend{}, config.Defaults(), nil)
	if err := g.store.Save(&state.Record{
		ID: "resp_parent", AccountID: "account-one", Stored: true,
		ClientSessionID: "client-parent", ConversationID: "native-parent",
		TrajectoryID: "trajectory-parent", RootCascadeID: "native-root",
	}); err != nil {
		t.Fatal(err)
	}
	if err := g.store.Save(&state.Record{
		ID: "resp_root", AccountID: "account-one", Stored: true,
		ClientSessionID: "client-root", ConversationID: "native-root",
		TrajectoryID: "trajectory-root", RootCascadeID: "native-root",
	}); err != nil {
		t.Fatal(err)
	}
	req := responses.Request{Metadata: map[string]string{
		"agp_parent_session_id": "client-parent",
		"agp_root_session_id":   "client-root",
		"agp_subagent_type":     "worker",
	}}
	seed := sessionSeed{
		Hint: sessionHint{
			ConversationID:  "native-child",
			ClientSessionID: "client-child",
		},
	}
	hint, err := g.server.commitSessionIdentity(context.Background(), req, "account-one", seed, protocol.Model{
		ID: "fixture-model", IsGemini: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hint.ConversationID != "native-child" || hint.ClientSessionID != "client-child" {
		t.Fatalf("child identity was not kept separate: %#v", hint)
	}
	if hint.ParentCascadeID != "native-parent" || hint.RootCascadeID != "native-root" || hint.SubagentType != "worker" {
		t.Fatalf("parent/root lineage was not resolved to native identities: %#v", hint)
	}
}
