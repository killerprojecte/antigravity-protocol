package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/promptprofile"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
	"github.com/killerprojecte/antigravity-protocol/internal/trace"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

type sessionHint struct {
	ConversationID  string            `json:"conversation_id"`
	ClientSessionID string            `json:"client_session_id,omitempty"`
	TrajectoryID    string            `json:"trajectory_id"`
	RootCascadeID   string            `json:"root_cascade_id"`
	ParentCascadeID string            `json:"parent_cascade_id,omitempty"`
	SubagentType    string            `json:"subagent_type,omitempty"`
	Invocation      int32             `json:"invocation"`
	ModelUsage      map[string]string `json:"model_usage,omitempty"`
}
type sessionState struct {
	Hint      sessionHint
	Next      int32
	UpdatedAt time.Time
}

// sessionSeed contains only request-local identity inputs. Selecting a seed must
// not mark a model as used: admission, context limits and queued cancellation can
// still prevent the request from reaching the backend.
type sessionSeed struct {
	Hint       sessionHint
	HadHistory bool
}
type capsuleCodec struct {
	store          *state.Store
	account        string
	hint           sessionHint
	promptBinding  string
	promptMismatch bool
	inheritProfile func(string) bool
}

// The first authenticated replay binding can fill a missing auto-detection.
// Every subsequent item, including a capsule, must match that same profile.
func (c *capsuleCodec) acceptsProfile(binding string) bool {
	if c.inheritProfile != nil {
		inherit := c.inheritProfile
		c.inheritProfile = nil
		if !inherit(binding) {
			return false
		}
		c.promptBinding = binding
	}
	return binding == c.promptBinding
}

type envelope struct {
	Capsule             responses.Capsule `json:"capsule"`
	Session             sessionHint       `json:"session"`
	PromptBridgeBinding string            `json:"prompt_bridge_binding,omitempty"`
}

func (c *capsuleCodec) Encode(v responses.Capsule) (string, error) {
	b, e := json.Marshal(envelope{Capsule: v, Session: c.hint, PromptBridgeBinding: c.promptBinding})
	if e != nil {
		return "", e
	}
	return c.store.Seal(b, "reasoning/v1/"+c.account)
}
func (c *capsuleCodec) Decode(v string) (responses.Capsule, error) {
	b, e := c.store.Unseal(v, "reasoning/v1/"+c.account)
	if e != nil {
		return responses.Capsule{}, e
	}
	var env envelope
	if e = json.Unmarshal(b, &env); e != nil {
		return responses.Capsule{}, e
	}
	if env.Capsule.Version != 1 {
		return responses.Capsule{}, errors.New("unsupported reasoning capsule version")
	}
	if !c.acceptsProfile(env.PromptBridgeBinding) {
		c.promptMismatch = true
		return responses.Capsule{}, errors.New("reasoning state belongs to another prompt profile")
	}
	c.hint = env.Session
	return env.Capsule, nil
}
func hintFrom(r *state.Record) sessionHint {
	return sessionHint{ConversationID: r.ConversationID, ClientSessionID: r.ClientSessionID, TrajectoryID: r.TrajectoryID, RootCascadeID: r.RootCascadeID, ParentCascadeID: r.ParentCascadeID, SubagentType: r.SubagentType, Invocation: r.Invocation, ModelUsage: protocol.Clone(r.ModelUsage)}
}

func stripEncryptedReasoningItem(item protocol.Object) protocol.Object {
	copied := protocol.Clone(item)
	if kind, _ := copied["type"].(string); kind == "reasoning" {
		delete(copied, "encrypted_content")
	}
	return copied
}

func stripEncryptedReasoning(items []protocol.Object) []protocol.Object {
	out := make([]protocol.Object, 0, len(items))
	for _, item := range items {
		cleaned := stripEncryptedReasoningItem(item)
		if kind, _ := cleaned["type"].(string); kind == "reasoning" {
			summary, _ := cleaned["summary"].([]any)
			content, _ := cleaned["content"].([]any)
			if len(summary) == 0 && len(content) == 0 {
				continue
			}
		}
		out = append(out, cleaned)
	}
	return out
}

type task struct {
	mu             sync.Mutex
	id             string
	account        string
	background     bool
	cancel         context.CancelFunc
	done           chan struct{}
	changed        chan struct{}
	events         []protocol.Object
	eventBytes     int
	response       protocol.Object
	err            error
	finished       bool
	explicitCancel bool
}

func (t *task) emit(event protocol.Object) error {
	copy := protocol.Clone(event)
	encoded, e := json.Marshal(copy)
	if e != nil {
		return e
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	limit := 63 << 20
	if isTerminalEvent(copy) {
		limit = 64 << 20
	}
	if t.eventBytes+len(encoded) > limit {
		return errors.New("stream event history exceeded 64 MiB")
	}
	t.eventBytes += len(encoded)
	t.events = append(t.events, copy)
	if r, ok := copy["response"].(map[string]any); ok {
		t.response = r
	}
	close(t.changed)
	t.changed = make(chan struct{})
	return nil
}

func isTerminalEvent(event protocol.Object) bool {
	kind, _ := event["type"].(string)
	return kind == "response.completed" || kind == "response.incomplete" || kind == "response.failed" || kind == "response.cancelled"
}
func (t *task) snapshot() protocol.Object {
	t.mu.Lock()
	defer t.mu.Unlock()
	return protocol.Clone(t.response)
}

func (s *Server) selectPromptBridge(r *http.Request, req responses.Request, codec *capsuleCodec) *responses.PromptBridgeOptions {
	if s.promptBridge == nil {
		return nil
	}
	name := s.cfg.PromptBridge.Profile
	switch name {
	case promptprofile.ClientProfile:
		name = strings.ToLower(strings.TrimSpace(r.Header.Get("X-Agp-Harness")))
	case promptprofile.AutoProfile:
		name = promptprofile.Detect(req, r.UserAgent(), r.Header.Get("Originator"))
		if name == "" {
			// A sealed turn can resolve during Convert. Only mutate the
			// request's copy, never a shared preset.
			local := *s.promptBridge
			codec.promptBinding = local.Binding
			codec.inheritProfile = func(binding string) bool {
				for _, profile := range s.profiles {
					if profile.Binding == binding {
						local = *profile
						return true
					}
				}
				return false
			}
			return &local
		}
	}
	bridge := s.profiles[name]
	if bridge == nil {
		bridge = s.promptBridge
	}
	codec.promptBinding = bridge.Binding
	return bridge
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	select {
	case <-s.ctx.Done():
		writeError(w, 503, "gateway_stopping", "The gateway is shutting down.", "")
		return
	default:
	}
	select {
	case s.admission <- struct{}{}:
	default:
		w.Header().Set("Retry-After", "1")
		writeError(w, 429, "gateway_busy", "The gateway request queue is full.", "")
		return
	}
	handedOff := false
	defer func() {
		if !handedOff {
			<-s.admission
		}
	}()
	recorder := trace.FromContext(r.Context())
	var req responses.Request
	decodeErr := decodeBody(w, r, s.cfg.MaxRequestBytes, &req)
	if err := decodeErr; err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			respondError(w, err)
		} else {
			writeError(w, 400, "invalid_json", err.Error(), "")
		}
		return
	}
	if req.Model == "" {
		writeError(w, 400, "missing_model", "model is required.", "model")
		return
	}
	if req.Background && req.Store != nil && !*req.Store {
		writeError(w, 400, "invalid_request_error", "Background responses require store: true.", "store")
		return
	}
	var prior *state.Record
	if req.PreviousResponseID != "" {
		var err error
		prior, err = s.store.Get(req.PreviousResponseID)
		if err != nil {
			respondError(w, err)
			return
		}
		status, _ := prior.Response["status"].(string)
		if status != "completed" && status != "incomplete" {
			writeError(w, 409, "response_not_complete", "The previous response has not completed successfully.", "previous_response_id")
			return
		}
	}
	preferred := ""
	if prior != nil {
		preferred = prior.AccountID
	}
	credentials, err := s.credentials(r, preferred)
	if err != nil {
		respondError(w, err)
		return
	}
	identity := credentials.Identity()
	backend := s.backend(credentials)
	// Model discovery and generation share one deadline. Keep discovery tied
	// to the HTTP caller even for a background job until it is accepted.
	deadline := time.Now().Add(time.Duration(s.cfg.RequestTimeoutSeconds) * time.Second)
	discovery, cancelDiscovery := context.WithDeadline(r.Context(), deadline)
	lookup := backend.Models
	if b, ok := backend.(interface {
		ModelsForGeneration(context.Context) ([]protocol.Model, error)
	}); ok {
		lookup = b.ModelsForGeneration
	}
	models, err := lookup(discovery)
	if err == nil {
		err = discovery.Err()
	}
	cancelDiscovery()
	if err != nil {
		respondError(w, err)
		return
	}
	var model protocol.Model
	for _, m := range models {
		if m.ID == req.Model {
			model = m
			break
		}
		for _, alias := range m.Aliases {
			if alias == req.Model {
				model = m
				break
			}
		}
		if model.ID != "" {
			break
		}
	}
	if model.ID == "" {
		writeError(w, 400, "model_not_found", "Requested model is not in this account's catalog; check GET /v1/models.", "model")
		return
	}
	// Public aliases remain in req.Model. Native history and opaque signatures
	// must all bind to the same resolved upstream model, including its variant.
	effort, _ := req.Reasoning["effort"].(string)
	model, err = wire.ResolveThinkingVariant(model, req.Model, effort)
	if err != nil {
		writeError(w, 400, "unsupported_parameter", err.Error(), "reasoning.effort")
		return
	}
	priorModelMismatch := prior != nil && prior.ModelID != model.ID
	codec := &capsuleCodec{store: s.store, account: identity.ID}
	bridge := s.selectPromptBridge(r, req, codec)
	if prior != nil && !codec.acceptsProfile(prior.PromptBridgeBinding) {
		writeError(w, 400, "prompt_profile_mismatch", "This response chain uses a different prompt mode, harness profile or system guardrails. Start a new conversation after changing the profile.", "previous_response_id")
		return
	}
	// An explicit gateway session extension maps to a stable native identity
	// across requests and process restarts. It is deliberately separate from
	// prompt_cache_key and generic client affinity headers.
	clientSessionID := req.Metadata["agp_session_id"]
	if clientSessionID == "" {
		clientSessionID = r.Header.Get("X-Agp-Session-ID")
	}
	if len(clientSessionID) > 512 {
		writeError(w, 400, "invalid_request_error", "Session identifiers cannot exceed 512 bytes.", "metadata.agp_session_id")
		return
	}
	if prior == nil && clientSessionID != "" {
		if existing, lookupErr := s.store.LookupSession(identity.ID, clientSessionID); lookupErr == nil {
			if !codec.acceptsProfile(existing.PromptBridgeBinding) {
				writeError(w, 400, "prompt_profile_mismatch", "This session uses a different prompt profile. Start a new session after changing the profile.", "metadata.agp_session_id")
				return
			}
			codec.hint = hintFrom(existing)
		} else if !errors.Is(lookupErr, state.ErrNotFound) {
			respondError(w, lookupErr)
			return
		}
	}
	var history []protocol.Object
	convertReq := req
	if prior != nil {
		if priorModelMismatch {
			// Cross-model continuations cannot reuse the prior model's native
			// reasoning/tool signatures. Rebuild visible history from the
			// stored Responses items with encrypted reasoning stripped.
			rebuilt := stripEncryptedReasoning(append(protocol.Clone(prior.Input), responseItems(prior.Response)...))
			current := req.Input
			switch v := current.(type) {
			case string:
				if v != "" {
					rebuilt = append(rebuilt, protocol.Object{"type": "message", "role": "user", "content": v})
				}
			case []any:
				for _, item := range v {
					if m, ok := item.(map[string]any); ok {
						rebuilt = append(rebuilt, protocol.Clone(m))
					}
				}
			}
			raw := make([]any, len(rebuilt))
			for i, item := range rebuilt {
				raw[i] = item
			}
			convertReq.Input = raw
		} else {
			history = protocol.Clone(prior.NativeContents)
		}
		codec.hint = hintFrom(prior)
	}
	// Plain assistant messages retain their Responses item IDs even when the
	// upstream model did not produce a thought signature or reasoning capsule.
	if list, ok := req.Input.([]any); ok {
		for _, v := range list {
			if item, ok := v.(map[string]any); ok {
				if itemID, _ := item["id"].(string); itemID != "" {
					if prev, found := s.store.LookupLineage(identity.ID, itemID); found {
						if !codec.acceptsProfile(prev.PromptBridgeBinding) {
							writeError(w, 400, "prompt_profile_mismatch", "Saved output uses another prompt profile. Start a new conversation after changing the profile.", "input")
							return
						}
						codec.hint = hintFrom(prev)
					}
				}
			}
		}
	}
	var replayPromptMismatch bool
	convertOpts := responses.ConvertOptions{Model: model, History: history, Codec: codec, PromptBridge: bridge,
		ResolveItem: func(id string) (protocol.Object, bool) {
			crossModel := false
			if prev, ok := s.store.LookupLineage(identity.ID, id); ok {
				if !codec.acceptsProfile(prev.PromptBridgeBinding) {
					replayPromptMismatch = true
					return nil, false
				}
				codec.hint = hintFrom(prev)
				if prev.ModelID != model.ID {
					crossModel = true
				}
			}
			item, ok := s.store.LookupItem(identity.ID, id)
			if !ok || !crossModel {
				return item, ok
			}
			return stripEncryptedReasoningItem(item), true
		},
		ResolveCall: func(id string) (protocol.Object, bool) {
			if prev, ok := s.store.LookupLineage(identity.ID, id); ok {
				if !codec.acceptsProfile(prev.PromptBridgeBinding) {
					replayPromptMismatch = true
					return nil, false
				}
				codec.hint = hintFrom(prev)
				if prev.ModelID != model.ID {
					// Do not attach another model's signed functionCall part.
					return nil, false
				}
			}
			return s.store.LookupCall(identity.ID, id)
		},
		ResolveTurn: func(id string) (responses.NativeTurn, bool) {
			prev, ok := s.store.LookupLineage(identity.ID, id)
			if !ok {
				return responses.NativeTurn{}, false
			}
			if !codec.acceptsProfile(prev.PromptBridgeBinding) {
				replayPromptMismatch = true
				return responses.NativeTurn{}, false
			}
			codec.hint = hintFrom(prev)
			if prev.ModelID != model.ID {
				// Skip whole-turn native replay so visible items continue unsigned.
				return responses.NativeTurn{}, false
			}
			status, _ := prev.Response["status"].(string)
			if len(prev.NativeTurn) == 0 || (status != "completed" && status != "incomplete") {
				return responses.NativeTurn{}, false
			}
			output := responseItems(prev.Response)
			for _, item := range output {
				if item["id"] == id {
					return responses.NativeTurn{ID: prev.ID, Contents: protocol.Clone(prev.NativeTurn), Items: protocol.Clone(output)}, true
				}
			}
			return responses.NativeTurn{}, false
		},
	}
	if prior != nil {
		convertOpts.SystemParts = protocol.Clone(prior.SystemParts)
		if prior.PromptBridgePrefixSHA256 != "" {
			convertOpts.PromptBridgeHistory = &responses.PromptBridgePrefix{Binding: prior.PromptBridgeBinding, SHA256: prior.PromptBridgePrefixSHA256}
		}
	}
	if catalog, ok := backend.(interface{ WebSearchAvailable() bool }); ok {
		convertOpts.OfferWebSearch = catalog.WebSearchAvailable()
	}
	converted, err := responses.Convert(convertReq, convertOpts)
	if replayPromptMismatch || codec.promptMismatch {
		writeError(w, 400, "prompt_profile_mismatch", "Saved reasoning or tools use another prompt mode, harness profile or system guardrails. Start a new conversation after changing the profile.", "input")
		return
	}
	if err != nil {
		respondError(w, err)
		return
	}
	seed, err := prepareSessionIdentity(r, req, codec.hint, prior)
	if err != nil {
		respondError(w, err)
		return
	}
	hint := seed.Hint
	codec.hint = hint
	native := converted.Native
	assembled, err := json.Marshal(native)
	if err != nil {
		respondError(w, err)
		return
	}
	if int64(len(assembled)) > s.cfg.MaxRequestBytes {
		writeError(w, 413, "context_too_large", "The assembled native conversation exceeds max_request_bytes. Compact the client conversation before continuing.", "input")
		return
	}
	native.ConversationID = hint.ConversationID
	native.TrajectoryID = hint.TrajectoryID
	native.RootCascadeID = hint.RootCascadeID
	native.ParentCascadeID = hint.ParentCascadeID
	native.SubagentType = hint.SubagentType
	native.Invocation = hint.Invocation
	native.Labels = protocol.Clone(hint.ModelUsage)
	stepContents := len(native.Contents)
	if converted.PromptBridgePrefix != nil {
		// The harness prefix projects instructions, not an additional agent
		// event. Exclude it from this compatibility counter; it still is not a
		// reconstruction of the reference CLI's internal trajectory event log.
		stepContents--
	}
	native.Step = int32(max(stepContents, 1))
	native.RequestType = "agent"
	native.EnableCredits = s.cfg.EnableCredits
	id := newID("resp_")
	if recorder != nil {
		recorder.Record("connection_context", map[string]any{
			"response_id":   id,
			"account_id":    identity.ID,
			"account_track": identity.Track,
			"public_model":  req.Model,
			"native_model":  model.ID,
			"route":         s.cfg.Route,
		}, nil)
	}
	now := time.Now().Unix()
	stored := req.Store == nil || *req.Store
	input := converted.Input
	if prior != nil && !priorModelMismatch {
		input = append(protocol.Clone(prior.Input), responseItems(prior.Response)...)
		input = append(input, converted.Input...)
	}
	assembledInput, err := json.Marshal(input)
	if err != nil {
		respondError(w, err)
		return
	}
	if int64(len(assembledInput)) > s.cfg.MaxRequestBytes {
		writeError(w, 413, "context_too_large", "The assembled Responses history exceeds max_request_bytes. Compact the client conversation before continuing.", "input")
		return
	}
	record := &state.Record{ID: id, AccountID: identity.ID, ModelID: model.ID, CreatedAt: now, Stored: stored, Input: input, SystemParts: converted.SystemParts, ConversationID: hint.ConversationID, ClientSessionID: hint.ClientSessionID, TrajectoryID: hint.TrajectoryID, RootCascadeID: hint.RootCascadeID, ParentCascadeID: hint.ParentCascadeID, SubagentType: hint.SubagentType, Invocation: hint.Invocation, Step: native.Step, ModelUsage: protocol.Clone(hint.ModelUsage)}
	record.PromptBridgeBinding = codec.promptBinding
	if converted.PromptBridgePrefix != nil {
		record.PromptBridgePrefixSHA256 = converted.PromptBridgePrefix.SHA256
	}
	ctx, cancel := context.WithDeadline(s.ctx, deadline)
	ctx = trace.WithRecorder(ctx, recorder)
	t := &task{id: id, account: identity.ID, background: req.Background, cancel: cancel, done: make(chan struct{}), changed: make(chan struct{}), response: protocol.Object{"id": id, "object": "response", "created_at": now, "model": req.Model, "status": "queued", "background": req.Background, "output": []any{}, "error": nil, "incomplete_details": nil, "usage": nil, "metadata": req.Metadata, "store": stored}}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		writeError(w, 503, "gateway_stopping", "The gateway is shutting down.", "")
		return
	}
	if len(s.tasks) >= s.cfg.MaxConcurrency*8 {
		s.mu.Unlock()
		cancel()
		w.Header().Set("Retry-After", "1")
		writeError(w, 429, "gateway_busy", "The gateway queue is full.", "")
		return
	}
	s.tasks[id] = t
	s.wg.Add(1)
	s.mu.Unlock()
	if req.Background {
		record.Response = t.snapshot()
		if err = s.store.Save(record); err != nil {
			s.mu.Lock()
			delete(s.tasks, id)
			s.mu.Unlock()
			s.wg.Done()
			cancel()
			respondError(w, err)
			return
		}
	}
	stop := func() bool { return false }
	if !req.Background {
		stop = context.AfterFunc(r.Context(), cancel)
	}
	handedOff = true
	releaseTrace := retainResponseTrace(r.Context())
	go func() {
		defer s.wg.Done()
		defer releaseTrace()
		s.run(ctx, t, req, seed, codec, model.ID, backend, native, record, stop)
	}()
	w.Header().Set("X-Request-ID", id)
	if req.Stream {
		s.follow(w, r, t, -1)
		if !req.Background {
			cancel()
		}
		return
	}
	if req.Background {
		writeJSON(w, 200, t.snapshot())
		return
	}
	select {
	case <-t.done:
		t.mu.Lock()
		err := t.err
		result := protocol.Clone(t.response)
		t.mu.Unlock()
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, 200, result)
	case <-r.Context().Done():
		cancel()
	}
}

func responseItems(r protocol.Object) []protocol.Object {
	var out []protocol.Object
	switch items := r["output"].(type) {
	case []any:
		for _, v := range items {
			if m, ok := v.(map[string]any); ok {
				out = append(out, m)
			}
		}
	case []protocol.Object:
		out = items
	}
	return out
}

func (s *Server) sessionIdentity(r *http.Request, req responses.Request, account string, hint sessionHint, prior *state.Record, model protocol.Model) (sessionHint, error) {
	seed, err := prepareSessionIdentity(r, req, hint, prior)
	if err != nil {
		return hint, err
	}
	return s.commitSessionIdentity(r.Context(), req, account, seed, model)
}

func prepareSessionIdentity(r *http.Request, req responses.Request, hint sessionHint, prior *state.Record) (sessionSeed, error) {
	hint = protocol.Clone(hint)
	// Only explicit gateway session identity is authoritative. Generic client
	// session headers may be cache-affinity keys (for example, OpenCode's
	// X-Session-ID), and prompt_cache_key is explicitly a cache hint in the
	// Responses API. Treating either as a native conversation identity merges
	// unrelated conversations and can collapse parent/child agent sessions.
	// Clients that need stable stateless continuity may use the documented
	// agp_session_id metadata extension or X-Agp-Session-ID header; normal
	// Responses chains should use previous_response_id.
	explicit := req.Metadata["agp_session_id"]
	if explicit == "" {
		explicit = r.Header.Get("X-Agp-Session-ID")
	}
	if len(explicit) > 512 {
		return sessionSeed{}, &responses.Error{Param: "metadata.agp_session_id", Code: "invalid_request_error", Message: "Session identifiers cannot exceed 512 bytes."}
	}
	if prior != nil {
		hint = hintFrom(prior)
		if explicit != "" && hint.ClientSessionID != "" && explicit != hint.ClientSessionID {
			return sessionSeed{}, &responses.Error{Param: "previous_response_id", Code: "session_mismatch", Message: "Explicit client session identity differs from the previous response."}
		}
	}
	if explicit != "" {
		if hint.ClientSessionID != "" && hint.ClientSessionID != explicit {
			return sessionSeed{}, &responses.Error{Param: "metadata.agp_session_id", Code: "session_mismatch", Message: "Explicit client session identity differs from the existing native session."}
		}
		hint.ClientSessionID = explicit
	}
	hadHistory := hint.ConversationID != ""
	if hint.ConversationID == "" {
		hint.ConversationID = newID("")
	}
	return sessionSeed{Hint: hint, HadHistory: hadHistory}, nil
}

// sessionStateLocked applies the same inactivity retention to in-memory session
// identities that persistent response lookups apply to saved records.
func (s *Server) sessionStateLocked(key string, now time.Time) (sessionState, bool) {
	existing, ok := s.sessions[key]
	if ok && s.cfg.ResponseTTLHours > 0 && !existing.UpdatedAt.IsZero() &&
		!now.Before(existing.UpdatedAt.Add(time.Duration(s.cfg.ResponseTTLHours)*time.Hour)) {
		s.deleteSessionLocked(key)
		return sessionState{}, false
	}
	return existing, ok
}

func (s *Server) deleteSessionLocked(key string) {
	if existing, ok := s.sessions[key]; ok && existing.Hint.ClientSessionID != "" {
		account, _, _ := strings.Cut(key, "\x00")
		delete(s.clientSessions, account+"\x00"+existing.Hint.ClientSessionID)
	}
	delete(s.sessions, key)
}

func (s *Server) lookupClientSession(account, clientSessionID string) (sessionHint, error) {
	s.mu.Lock()
	conversation := s.clientSessions[account+"\x00"+clientSessionID]
	existing, ok := s.sessionStateLocked(account+"\x00"+conversation, time.Now())
	s.mu.Unlock()
	if conversation != "" && ok {
		return protocol.Clone(existing.Hint), nil
	}
	if s.store == nil {
		return sessionHint{}, state.ErrNotFound
	}
	record, err := s.store.LookupSession(account, clientSessionID)
	if err != nil {
		return sessionHint{}, err
	}
	return hintFrom(record), nil
}

// commitSessionIdentity runs immediately before backend.Generate, after local
// validation, admission and execution-slot acquisition. It merges the latest
// session state under the mutex so concurrently dispatched requests do not lose
// cumulative model usage. A dispatched inference is never rolled back merely
// because the backend later fails or the caller disconnects.
func (s *Server) commitSessionIdentity(ctx context.Context, req responses.Request, account string, seed sessionSeed, model protocol.Model) (sessionHint, error) {
	if err := ctx.Err(); err != nil {
		return sessionHint{}, err
	}
	// A replayed older capsule can replace the create-time hint. Merge the
	// newest saved/session identity again at dispatch so restart recovery does
	// not rewind invocation or model-family usage to that old transcript.
	if clientID := seed.Hint.ClientSessionID; clientID != "" {
		latest, err := s.lookupClientSession(account, clientID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return sessionHint{}, err
		}
		if err == nil {
			if seed.HadHistory && seed.Hint.ConversationID != latest.ConversationID {
				return sessionHint{}, &responses.Error{Param: "metadata.agp_session_id", Code: "session_mismatch", Message: "The client session is already bound to another native conversation."}
			}
			if !seed.HadHistory {
				seed.Hint = latest
				seed.HadHistory = true
			} else {
				seed.Hint = protocol.Clone(seed.Hint)
				seed.Hint.Invocation = max(seed.Hint.Invocation, latest.Invocation)
				if seed.Hint.ModelUsage == nil {
					seed.Hint.ModelUsage = protocol.Clone(latest.ModelUsage)
				} else {
					for key, value := range latest.ModelUsage {
						if value == "true" {
							seed.Hint.ModelUsage[key] = value
						}
					}
				}
			}
		}
	}
	// Resolve external parent/root keys before taking the in-memory session lock;
	// bbolt reads must not serialize unrelated inference dispatches.
	var resolvedParentCascadeID, resolvedRootCascadeID string
	if parentSessionID := req.Metadata["agp_parent_session_id"]; parentSessionID != "" {
		if len(parentSessionID) > 512 {
			return sessionHint{}, &responses.Error{Param: "metadata.agp_parent_session_id", Code: "invalid_request_error", Message: "Parent session identifiers cannot exceed 512 bytes."}
		}
		parent, err := s.lookupClientSession(account, parentSessionID)
		if err != nil {
			if !errors.Is(err, state.ErrNotFound) {
				return sessionHint{}, err
			}
			return sessionHint{}, &responses.Error{Param: "metadata.agp_parent_session_id", Code: "invalid_request_error", Message: "The referenced parent session is not known to this account."}
		}
		resolvedParentCascadeID = parent.ConversationID
		if req.Metadata["agp_root_cascade_id"] == "" {
			resolvedRootCascadeID = parent.RootCascadeID
			if resolvedRootCascadeID == "" {
				resolvedRootCascadeID = parent.ConversationID
			}
		}
	}
	if rootSessionID := req.Metadata["agp_root_session_id"]; rootSessionID != "" {
		if len(rootSessionID) > 512 {
			return sessionHint{}, &responses.Error{Param: "metadata.agp_root_session_id", Code: "invalid_request_error", Message: "Root session identifiers cannot exceed 512 bytes."}
		}
		root, err := s.lookupClientSession(account, rootSessionID)
		if err != nil {
			if !errors.Is(err, state.ErrNotFound) {
				return sessionHint{}, err
			}
			return sessionHint{}, &responses.Error{Param: "metadata.agp_root_session_id", Code: "invalid_request_error", Message: "The referenced root session is not known to this account."}
		}
		resolvedRootCascadeID = root.ConversationID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return sessionHint{}, err
	}
	now := time.Now()
	hint := protocol.Clone(seed.Hint)
	// First requests for the same explicit client key can pass validation in
	// parallel before either record is saved. Allocate their native identity
	// atomically here, at dispatch, rather than allowing independent UUIDs.
	clientKey := ""
	if hint.ClientSessionID != "" {
		clientKey = account + "\x00" + hint.ClientSessionID
		if conversation, ok := s.clientSessions[clientKey]; ok {
			if _, active := s.sessionStateLocked(account+"\x00"+conversation, now); active {
				if seed.HadHistory && hint.ConversationID != conversation {
					return sessionHint{}, &responses.Error{Param: "metadata.agp_session_id", Code: "session_mismatch", Message: "The client session is already bound to another native conversation."}
				}
				hint.ConversationID = conversation
			} else {
				delete(s.clientSessions, clientKey)
			}
		}
	}
	key := account + "\x00" + hint.ConversationID
	invocation := int32(0)
	if seed.HadHistory {
		invocation = hint.Invocation + 1
	}
	if existing, ok := s.sessionStateLocked(key, now); ok {
		clientSessionID := hint.ClientSessionID
		if clientSessionID != "" && existing.Hint.ClientSessionID != "" && clientSessionID != existing.Hint.ClientSessionID {
			return sessionHint{}, &responses.Error{Param: "metadata.agp_session_id", Code: "session_mismatch", Message: "The native conversation is already bound to another client session."}
		}
		if hint.TrajectoryID == "" {
			hint = protocol.Clone(existing.Hint)
			if clientSessionID != "" {
				hint.ClientSessionID = clientSessionID
			}
		}
		if hint.ClientSessionID == "" {
			// Older capsules predate the client-session field. A replay of one
			// must not erase a binding established by a more recent request.
			hint.ClientSessionID = existing.Hint.ClientSessionID
		}
		invocation = max(invocation, existing.Next)
		if hint.ModelUsage == nil {
			hint.ModelUsage = protocol.Clone(existing.Hint.ModelUsage)
		} else {
			hint.ModelUsage = protocol.Clone(hint.ModelUsage)
			for label, value := range existing.Hint.ModelUsage {
				if value == "true" {
					hint.ModelUsage[label] = "true"
				}
			}
		}
	}
	if hint.TrajectoryID == "" {
		hint.TrajectoryID = newID("")
	}
	if hint.RootCascadeID == "" {
		hint.RootCascadeID = hint.ConversationID
	}
	for key, value := range req.Metadata {
		switch key {
		case "agp_parent_session_id", "agp_root_session_id":
			// Resolved below in deterministic order, outside the session lock.
		case "agp_parent_cascade_id":
			// Advanced native integrations may supply an already-resolved
			// cascade ID. Portable client session metadata takes precedence.
			hint.ParentCascadeID = value
		case "agp_root_cascade_id":
			hint.RootCascadeID = value
		case "agp_subagent_type":
			hint.SubagentType = value
		}
	}
	if resolvedParentCascadeID != "" {
		hint.ParentCascadeID = resolvedParentCascadeID
	}
	if resolvedRootCascadeID != "" {
		hint.RootCascadeID = resolvedRootCascadeID
	}
	hint.Invocation = invocation
	if hint.ModelUsage == nil && (seed.HadHistory || invocation > 0) {
		hint.ModelUsage = map[string]string{}
	}
	hint.ModelUsage = wire.ModelUsageLabels(model, hint.ModelUsage)
	_, updating := s.sessions[key]
	if !updating && len(s.sessions) >= s.cfg.MaxResponseRecords {
		oldest := ""
		var at time.Time
		for k, v := range s.sessions {
			if oldest == "" || v.UpdatedAt.Before(at) {
				oldest = k
				at = v.UpdatedAt
			}
		}
		s.deleteSessionLocked(oldest)
	}
	s.sessions[key] = sessionState{Hint: hint, Next: invocation + 1, UpdatedAt: now}
	if hint.ClientSessionID != "" {
		if s.clientSessions == nil {
			s.clientSessions = map[string]string{}
		}
		s.clientSessions[account+"\x00"+hint.ClientSessionID] = hint.ConversationID
	}
	return hint, nil
}

func (s *Server) run(ctx context.Context, t *task, req responses.Request, seed sessionSeed, codec *capsuleCodec, model string, backend protocol.Backend, native *protocol.GenerateRequest, record *state.Record, stop func() bool) {
	defer func() { <-s.admission }()
	defer t.cancel()
	defer stop()
	var terminal protocol.Object
	emit := func(event protocol.Object) error {
		if isTerminalEvent(event) {
			terminal = protocol.Clone(event)
			return nil
		}
		if err := t.emit(event); err != nil {
			return err
		}
		recordResponseEvent(ctx, event)
		return nil
	}
	stream := responses.NewStream(req, responses.StreamOptions{
		ID: t.id, CreatedAt: record.CreatedAt, Model: model, Codec: codec, Emit: emit,
		OnUsage: s.usageRecorder(t.account, t.id),
	})
	var result protocol.Object
	var usage *protocol.Usage
	var err error
	if err = s.limiter.Acquire(ctx); err == nil {
		defer s.limiter.Release()
	}
	if err == nil {
		err = stream.Start()
	}
	if err == nil {
		var hint sessionHint
		hint, err = s.commitSessionIdentity(ctx, req, t.account, seed, native.Model)
		if err == nil {
			// Stream holds the codec pointer, but no upstream chunk or reasoning
			// capsule exists yet. Both persisted state and future capsules must
			// carry the identity assigned at actual backend dispatch.
			codec.hint = hint
			native.ConversationID = hint.ConversationID
			native.TrajectoryID = hint.TrajectoryID
			native.RootCascadeID = hint.RootCascadeID
			native.ParentCascadeID = hint.ParentCascadeID
			native.SubagentType = hint.SubagentType
			native.Invocation = hint.Invocation
			native.Labels = protocol.Clone(hint.ModelUsage)
			record.ConversationID = hint.ConversationID
			record.ClientSessionID = hint.ClientSessionID
			record.TrajectoryID = hint.TrajectoryID
			record.RootCascadeID = hint.RootCascadeID
			record.ParentCascadeID = hint.ParentCascadeID
			record.SubagentType = hint.SubagentType
			record.Invocation = hint.Invocation
			record.ModelUsage = protocol.Clone(hint.ModelUsage)
			ctx = wire.WithRequestLogger(ctx, s.logger.With("response_id", t.id))
			usage, err = stream.Generate(ctx, backend, native)
		}
	}
	if err == nil {
		result, err = stream.Finish(usage)
	}
	if err != nil {
		failed, e := stream.Fail(err)
		if failed != nil {
			result = failed
		}
		if e != nil {
			s.logger.Error("could not emit failure", "response_id", t.id)
		}
	}
	if result == nil {
		result = t.snapshot()
		result["status"] = "failed"
	}
	t.mu.Lock()
	cancelled := t.explicitCancel
	t.mu.Unlock()
	if cancelled {
		result["status"] = "cancelled"
		result["error"] = nil
		result["incomplete_details"] = nil
		result["completed_at"] = nil
	}
	result["background"] = req.Background
	result["store"] = record.Stored
	if terminal != nil {
		if cancelled {
			terminal["type"] = "response.cancelled"
		}
		terminal["response"] = protocol.Clone(result)
		encoded, encodeErr := json.Marshal(terminal)
		t.mu.Lock()
		fits := t.eventBytes+len(encoded) <= 64<<20
		t.mu.Unlock()
		if encodeErr != nil || !fits {
			err = &protocol.Error{Status: 502, Code: "output_too_large", Message: "The output exceeded the 64 MiB event history limit."}
			result = protocol.Object{"id": t.id, "object": "response", "created_at": record.CreatedAt, "model": req.Model, "status": "failed", "background": req.Background, "store": record.Stored, "output": []any{}, "usage": nil, "error": protocol.Object{"code": "server_error", "message": err.Error()}}
			terminal["response"] = protocol.Clone(result)
			terminal["type"] = "response.failed"
		}
	}
	record.Response = protocol.Clone(result)
	terminalStatus, _ := result["status"].(string)
	if terminalStatus == "completed" || terminalStatus == "incomplete" {
		record.NativeTurn = stream.NativeOutput()
	} else {
		record.NativeTurn = nil
	}
	record.NativeContents = append(protocol.Clone(native.Contents), record.NativeTurn...)
	record.Calls = stream.Calls()
	if record.Stored && req.Background {
		t.mu.Lock()
		record.Events = protocol.Clone(t.events)
		t.mu.Unlock()
		if terminal != nil {
			record.Events = append(record.Events, protocol.Clone(terminal))
		}
	}
	if saveErr := s.store.Save(record); saveErr != nil {
		s.logger.Error("could not persist response", "response_id", t.id, "error", saveErr)
		if err == nil {
			err = fmt.Errorf("could not persist response: %w", saveErr)
			result["status"] = "failed"
			result["error"] = protocol.Object{"code": "state_write_failed", "message": "Could not persist the response."}
		}
	}
	if terminal != nil {
		terminal["response"] = protocol.Clone(result)
		if result["status"] == "failed" {
			terminal["type"] = "response.failed"
		}
		encoded, _ := json.Marshal(terminal)
		t.mu.Lock()
		fits := t.eventBytes+len(encoded) <= 64<<20
		t.mu.Unlock()
		if !fits {
			result = protocol.Object{"id": t.id, "object": "response", "created_at": record.CreatedAt, "model": req.Model, "status": "failed", "background": req.Background, "store": record.Stored, "output": []any{}, "error": protocol.Object{"code": "server_error", "message": "Output or persistence exceeded the gateway's response limits."}}
			terminal["response"] = protocol.Clone(result)
			terminal["type"] = "response.failed"
			if err == nil {
				err = &protocol.Error{Status: 502, Code: "output_too_large", Message: "Output exceeded the gateway's response limits."}
			}
		}
		if e := t.emit(terminal); e != nil {
			if err == nil {
				err = e
			}
		} else {
			recordResponseEvent(ctx, terminal)
		}
	}
	t.mu.Lock()
	t.response = protocol.Clone(result)
	t.err = err
	t.finished = true
	close(t.changed)
	close(t.done)
	t.mu.Unlock()
	s.mu.Lock()
	delete(s.tasks, t.id)
	s.mu.Unlock()
	status, _ := result["status"].(string)
	logger := s.logger
	if native.HostedSearchName != "" {
		logger = logger.With("hosted_search_tool", native.HostedSearchName)
	}
	logger.With("response_id", t.id, "model", model, "status", status).LogAttrs(ctx, slog.LevelInfo, "response finished", wire.UsageLogAttrs(usage)...)
}

func (s *Server) follow(w http.ResponseWriter, r *http.Request, t *task, after int) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	controller := http.NewResponseController(w)
	_ = controller.Flush()
	index := 0
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		t.mu.Lock()
		available := len(t.events)
		var batch []protocol.Object
		if index < available {
			batch = append(batch, t.events[index:]...)
		}
		done, changed := t.finished, t.changed
		t.mu.Unlock()
		for _, event := range batch {
			if sequenceNumber(event) > int64(after) {
				if err := writeSSE(w, event); err != nil {
					return
				}
			}
			index++
		}
		if len(batch) > 0 {
			if err := controller.Flush(); err != nil {
				return
			}
		}
		if done {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}
		}
	}
}

func sequenceNumber(event protocol.Object) int64 {
	switch v := event["sequence_number"].(type) {
	case int:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	return -1
}
func writeSSE(w http.ResponseWriter, event protocol.Object) error {
	b, e := json.Marshal(event)
	if e != nil {
		return e
	}
	_, e = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], b)
	return e
}

func (s *Server) responseResource(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/v1/responses/")
	parts := strings.Split(path, "/")
	id := parts[0]
	if !strings.HasPrefix(id, "resp_") || len(id) > 128 {
		writeError(w, 404, "response_not_found", "Response not found.", "")
		return
	}
	s.mu.Lock()
	t := s.tasks[id]
	s.mu.Unlock()
	if len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost {
		if t == nil {
			record, err := s.store.Get(id)
			if err != nil {
				respondError(w, err)
				return
			}
			writeJSON(w, 200, record.Response)
			return
		}
		if !t.background {
			writeError(w, 400, "invalid_request_error", "Only background responses can be cancelled through this endpoint; disconnect foreground requests to cancel.", "")
			return
		}
		t.mu.Lock()
		t.explicitCancel = true
		t.mu.Unlock()
		t.cancel()
		select {
		case <-t.done:
			writeJSON(w, 200, t.snapshot())
		case <-r.Context().Done():
		}
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		if t != nil {
			writeError(w, 409, "response_in_progress", "Cancel the running response before deleting it.", "")
			return
		}
		if err := s.store.Delete(id); err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, 200, protocol.Object{"id": id, "object": "response.deleted", "deleted": true})
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 405, "method_not_allowed", "Method not allowed.", "")
		return
	}
	stream := r.URL.Query().Get("stream") == "true"
	after := -1
	if value := r.URL.Query().Get("starting_after"); value != "" {
		var err error
		after, err = strconv.Atoi(value)
		if err != nil || after < 0 {
			writeError(w, 400, "invalid_request_error", "starting_after must be a nonnegative sequence number.", "starting_after")
			return
		}
	}
	if len(parts) == 1 && t != nil {
		if !t.background {
			writeError(w, 409, "response_in_progress", "Foreground response is still running.", "")
			return
		}
		if stream {
			s.follow(w, r, t, after)
		} else {
			writeJSON(w, 200, t.snapshot())
		}
		return
	}
	record, err := s.store.Get(id)
	if err != nil {
		respondError(w, err)
		return
	}
	if len(parts) == 2 && parts[1] == "input_items" {
		s.inputItems(w, r, record)
		return
	}
	if len(parts) != 1 {
		writeError(w, 404, "not_found", "Unknown response endpoint.", "")
		return
	}
	if stream {
		if len(record.Events) == 0 {
			writeError(w, 400, "events_not_stored", "Stream retrieval is supported for background responses.", "stream")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		for _, event := range record.Events {
			if sequenceNumber(event) > int64(after) {
				if err = writeSSE(w, event); err != nil {
					return
				}
			}
		}
		_ = http.NewResponseController(w).Flush()
		return
	}
	writeJSON(w, 200, record.Response)
}

func (s *Server) inputItems(w http.ResponseWriter, r *http.Request, record *state.Record) {
	input := protocol.Clone(record.Input)
	for i, item := range input {
		if id, _ := item["id"].(string); id == "" {
			item["id"] = fmt.Sprintf("item_%s_%d", strings.TrimPrefix(record.ID, "resp_"), i)
		}
	}
	order := r.URL.Query().Get("order")
	if order != "asc" && order != "desc" && order != "" {
		writeError(w, 400, "invalid_request_error", "order must be asc or desc.", "order")
		return
	}
	if order != "asc" {
		for i, j := 0, len(input)-1; i < j; i, j = i+1, j-1 {
			input[i], input[j] = input[j], input[i]
		}
	}
	if cursor := r.URL.Query().Get("after"); cursor != "" {
		found := -1
		for i, item := range input {
			if item["id"] == cursor {
				found = i
				break
			}
		}
		if found < 0 {
			writeError(w, 400, "invalid_request_error", "Input item cursor was not found.", "after")
			return
		}
		input = input[found+1:]
	}
	limit := 20
	if value := r.URL.Query().Get("limit"); value != "" {
		var err error
		limit, err = strconv.Atoi(value)
		if err != nil || limit < 1 || limit > 100 {
			writeError(w, 400, "invalid_request_error", "limit must be 1..100.", "limit")
			return
		}
	}
	more := len(input) > limit
	if more {
		input = input[:limit]
	}
	var first, last any
	if len(input) > 0 {
		first = input[0]["id"]
		last = input[len(input)-1]["id"]
	} else {
		input = []protocol.Object{}
	}
	writeJSON(w, 200, protocol.Object{"object": "list", "data": input, "first_id": first, "last_id": last, "has_more": more})
}
