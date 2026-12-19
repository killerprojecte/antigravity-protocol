package gateway

import (
	"strconv"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

// Each Stream invokes the recorder serially, once per upstream call. Missing
// snapshots consume an ordinal but never create a synthetic zero-usage row.
func (s *Server) usageRecorder(account, responseID string) func(string, *protocol.Usage) {
	ordinal := 0
	return func(model string, usage *protocol.Usage) {
		ordinal++
		if usage == nil {
			return
		}
		if model == "" {
			model = "unknown"
		}
		event := state.UsageEvent{
			ID: responseID + ":" + strconv.Itoa(ordinal), Account: account, Model: model, At: time.Now().UTC(),
			Input: usage.InputTokens, Output: usage.OutputTokens, Read: usage.CachedTokens, Reasoning: usage.ReasoningTokens,
		}
		if usage.CacheWriteTokens != nil {
			written := *usage.CacheWriteTokens
			event.Write = &written
		}
		// Never wait for the ledger in a streaming callback. Shutdown drains
		// these writes even if the client disconnected or store:false was set.
		s.wg.Go(func() {
			if err := s.store.RecordUsage(event); err != nil {
				s.logger.Warn("could not persist usage", "usage_id", event.ID, "error", err)
			}
		})
	}
}
