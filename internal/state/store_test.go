package state

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestEncryptedPersistenceIndicesAndDelete(t *testing.T) {
	dir := t.TempDir()
	s, e := Open(dir, Options{})
	if e != nil {
		t.Fatal(e)
	}
	r := &Record{ID: "resp_test", AccountID: "one", Stored: true, ClientSessionID: "private-client-session-fixture", TrajectoryID: "trajectory", Input: []protocol.Object{{"role": "user", "content": "private-prompt-fixture"}}, Response: protocol.Object{"output": []protocol.Object{{"id": "msg_one", "type": "message", "content": []any{}}}}, NativeTurn: []protocol.Object{{"role": "model", "parts": []protocol.Object{{"text": "native", "thoughtSignature": "signed"}}}}, Calls: map[string]protocol.Object{"call_one": {"functionCall": protocol.Object{"id": "call_one", "name": "tool", "args": protocol.Object{}}, "thoughtSignature": "private-signature-fixture"}}}
	if e = s.Save(r); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.LookupItem("one", "msg_one"); !ok {
		t.Fatal("missing item")
	}
	if _, ok := s.LookupCall("two", "call_one"); ok {
		t.Fatal("cross-account lookup succeeded")
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(filepath.Join(dir, "responses.db"))
	if e != nil {
		t.Fatal(e)
	}
	for _, secret := range []string{"private-prompt-fixture", "private-signature-fixture", "private-client-session-fixture"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("plaintext in database")
		}
	}
	s, e = Open(dir, Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	got, e := s.Get(r.ID)
	if e != nil || got.Input[0]["content"] != "private-prompt-fixture" || len(got.NativeTurn) != 1 || got.NativeTurn[0]["role"] != "model" {
		t.Fatalf("reopen: %v %#v", e, got)
	}
	session, e := s.LookupSession("one", "private-client-session-fixture")
	if e != nil || session.ID != r.ID {
		t.Fatalf("explicit session index did not survive restart: %#v %v", session, e)
	}
	if e = s.Delete(r.ID); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.LookupCall("one", "call_one"); ok {
		t.Fatal("stale call index")
	}
	if _, ok := s.LookupItem("one", "msg_one"); ok {
		t.Fatal("stale item index")
	}
}

func TestExplicitClientSessionIndexTracksLatestRecordAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Save(&Record{ID: "resp_session_1", AccountID: "account-a", Stored: true, ClientSessionID: "codex-thread-1", TrajectoryID: "trajectory", Response: protocol.Object{"status": "completed"}}); err != nil {
		t.Fatal(err)
	}
	if err = s.Save(&Record{ID: "resp_session_2", AccountID: "account-a", Stored: true, ClientSessionID: "codex-thread-1", TrajectoryID: "trajectory", Response: protocol.Object{"status": "completed"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.LookupSession("account-b", "codex-thread-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-account session lookup succeeded: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.LookupSession("account-a", "codex-thread-1")
	if err != nil || got.ID != "resp_session_2" {
		t.Fatalf("session index did not restore latest record: got=%#v err=%v", got, err)
	}
	if err = s.Delete("resp_session_2"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.LookupSession("account-a", "codex-thread-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted latest session record remained indexed: %v", err)
	}
}

func TestStoreFalseRetainsOnlyBoundedToolReplayState(t *testing.T) {
	s, e := Open(t.TempDir(), Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	r := &Record{ID: "resp_private", AccountID: "one", Stored: false, ClientSessionID: "private-client-session", Response: protocol.Object{"output": []protocol.Object{{"id": "msg_secret"}}}, Input: []protocol.Object{{"text": "input"}}, NativeContents: []protocol.Object{{"parts": []any{}}}, NativeTurn: []protocol.Object{{"role": "model"}}, SystemParts: []protocol.Object{{"text": "system"}}, Calls: map[string]protocol.Object{"call": {"functionCall": protocol.Object{"id": "call", "name": "echo", "args": protocol.Object{}}}}}
	if e = s.Save(r); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Get(r.ID); !errors.Is(e, ErrNotFound) {
		t.Fatalf("store:false response exposed: %v", e)
	}
	lineage, ok := s.LookupLineage("one", "call")
	if !ok {
		t.Fatal("lost call metadata")
	}
	if lineage.Response != nil || lineage.Input != nil || lineage.NativeContents != nil || lineage.NativeTurn != nil || lineage.SystemParts != nil {
		t.Fatal("store:false persisted conversation")
	}
	if _, ok = s.LookupItem("one", "msg_secret"); ok {
		t.Fatal("store:false exposed item")
	}
	if _, e = s.LookupSession("one", "private-client-session"); !errors.Is(e, ErrNotFound) {
		t.Fatalf("store:false persisted client session mapping: %v", e)
	}
}

func TestExplicitSessionLookupHonorsTTLWithoutPruning(t *testing.T) {
	now := time.Unix(1000, 0)
	s, err := Open(t.TempDir(), Options{TTL: time.Hour, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Save(&Record{ID: "resp_session", AccountID: "account", Stored: true, ClientSessionID: "client", TrajectoryID: "trajectory"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if _, err := s.LookupSession("account", "client"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session was restored: %v", err)
	}
}

func TestHistoryReplayDoesNotReplaceOriginalOutputOwner(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	output := protocol.Object{"id": "msg_original", "type": "message", "role": "assistant", "content": []any{}}
	first := &Record{ID: "resp_first", AccountID: "account", Stored: true, Response: protocol.Object{"output": []any{output}}, NativeTurn: []protocol.Object{{"role": "model", "parts": []protocol.Object{{"text": "original", "thoughtSignature": "AQID"}}}}}
	if err := s.Save(first); err != nil {
		t.Fatal(err)
	}
	second := &Record{ID: "resp_second", AccountID: "account", Stored: true, Input: []protocol.Object{output}, Response: protocol.Object{"output": []any{protocol.Object{"id": "msg_second", "type": "message", "content": []any{}}}}}
	if err := s.Save(second); err != nil {
		t.Fatal(err)
	}
	origin, ok := s.LookupLineage("account", "msg_original")
	if !ok || origin.ID != first.ID || len(origin.NativeTurn) != 1 {
		t.Fatalf("historical input replaced native output origin: %#v", origin)
	}
	if err := s.Delete(second.ID); err != nil {
		t.Fatal(err)
	}
	origin, ok = s.LookupLineage("account", "msg_original")
	if !ok || origin.ID != first.ID {
		t.Fatal("deleting a later response deleted the earlier output owner")
	}
}

func TestExplicitSessionKeepsNewestDispatchWhenEarlierResponseFinishesLast(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, invocation := range []int32{1, 0} {
		id := "resp_later"
		if invocation == 0 {
			id = "resp_earlier"
		}
		if err := s.Save(&Record{ID: id, AccountID: "account", Stored: true, ClientSessionID: "client", TrajectoryID: "trajectory", ConversationID: "native", Invocation: invocation}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	latest, err := s.LookupSession("account", "client")
	if err != nil || latest.ID != "resp_later" || latest.Invocation != 1 {
		t.Fatalf("out-of-order completion regressed restart identity: %#v %v", latest, err)
	}
}

func TestTTLAndCapacityPruneUpdatedRecords(t *testing.T) {
	now := time.Unix(1000, 0)
	s, e := Open(t.TempDir(), Options{TTL: time.Hour, MaxRecords: 2, Now: func() time.Time { return now }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	for _, id := range []string{"resp_a", "resp_b", "resp_b", "resp_c"} {
		if e = s.Save(&Record{ID: id, AccountID: "one", Stored: true, Response: protocol.Object{}, Calls: map[string]protocol.Object{id: {"value": id}}}); e != nil {
			t.Fatal(e)
		}
		now = now.Add(time.Second)
	}
	if _, e = s.Get("resp_a"); !errors.Is(e, ErrNotFound) {
		t.Fatal("capacity did not evict oldest")
	}
	if _, e = s.Get("resp_b"); e != nil {
		t.Fatal("update overcounted records", e)
	}
	now = now.Add(2 * time.Hour)
	if e = s.Prune(); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.LookupCall("one", "resp_c"); ok {
		t.Fatal("expired call still found")
	}
}

func TestOpaqueEnvelopeAccountBindingAndTamper(t *testing.T) {
	s, e := Open(t.TempDir(), Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	sealed, e := s.Seal([]byte("signed reasoning"), "account/a")
	if e != nil {
		t.Fatal(e)
	}
	plain, e := s.Unseal(sealed, "account/a")
	if e != nil || string(plain) != "signed reasoning" {
		t.Fatal(e)
	}
	if _, e = s.Unseal(sealed, "account/b"); e == nil {
		t.Fatal("wrong account accepted")
	}
	mutated := []byte(sealed)
	if mutated[12] == 'A' {
		mutated[12] = 'B'
	} else {
		mutated[12] = 'A'
	}
	if _, e = s.Unseal(string(mutated), "account/a"); e == nil {
		t.Fatal("modified envelope accepted")
	}
}

func TestRestartFailsInterruptedBackgroundAndResolvesInputItems(t *testing.T) {
	dir := t.TempDir()
	s, e := Open(dir, Options{})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Save(&Record{ID: "resp_interrupted", AccountID: "one", Stored: true, Response: protocol.Object{"status": "in_progress"}, Input: []protocol.Object{{"role": "user", "content": "hello"}}}); e != nil {
		t.Fatal(e)
	}
	r, e := s.Get("resp_interrupted")
	if e != nil {
		t.Fatal(e)
	}
	inputID, _ := r.Input[0]["id"].(string)
	if inputID == "" {
		t.Fatal("input item has no persistent ID")
	}
	if _, ok := s.LookupItem("one", inputID); !ok {
		t.Fatal("input item reference cannot resolve")
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(dir, Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	r, e = s.Get("resp_interrupted")
	if e != nil {
		t.Fatal(e)
	}
	if r.Response["status"] != "failed" {
		t.Fatalf("orphaned background remained active: %#v", r.Response)
	}
}
