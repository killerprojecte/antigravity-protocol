package wire

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// Native 1.5.28 NewCodeAssistClient initializes its quota-summary cache with
// 300 seconds. Explicit /usage refresh bypasses that cache. See AUDIT_QUOTA.md.
const quotaCacheTTL = 5 * time.Minute

type quotaFetch struct {
	done chan struct{}
	data protocol.Object
	err  error
}

func (c *Client) Quota(ctx context.Context) (protocol.Object, error) {
	return c.QuotaWithRefresh(ctx, false)
}

func (c *Client) RefreshQuota(ctx context.Context) (protocol.Object, error) {
	return c.QuotaWithRefresh(ctx, true)
}

// QuotaWithRefresh shares an in-flight fetch per account, including concurrent
// forced refreshes. Waiters can leave immediately when their context is canceled;
// no mutex is held across discovery or the upstream request.
func (c *Client) QuotaWithRefresh(ctx context.Context, force bool) (protocol.Object, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.quotaMu.Lock()
	if pending := c.quotaInFlight; pending != nil {
		c.quotaMu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pending.done:
			return protocol.Clone(pending.data), pending.err
		}
	}
	if !force && c.quotaData != nil && time.Since(c.quotaAt) < quotaCacheTTL {
		data := protocol.Clone(c.quotaData)
		c.quotaMu.Unlock()
		return data, nil
	}
	pending := &quotaFetch{done: make(chan struct{})}
	c.quotaInFlight = pending
	c.quotaMu.Unlock()

	data, err := c.fetchQuota(ctx)
	c.quotaMu.Lock()
	if err == nil {
		c.quotaAt = time.Now()
		c.quotaData = protocol.Clone(data)
	}
	pending.data, pending.err = data, err
	c.quotaInFlight = nil
	close(pending.done)
	c.quotaMu.Unlock()
	return protocol.Clone(data), err
}

func (c *Client) fetchQuota(ctx context.Context) (protocol.Object, error) {
	if err := c.prepare(ctx); err != nil {
		return nil, fmt.Errorf("prepare account before quota lookup: %w", err)
	}
	c.mu.Lock()
	project := c.project
	c.mu.Unlock()
	body := protocol.Object{}
	if project != "" {
		body["project"] = project
	}
	// The CCPA response has a remaining_fraction/remaining_amount oneof and
	// float32 fractions. Decode with the original descriptors, just as the CLI
	// does, instead of accepting invented envelopes or AICode field names.
	decoded, err := c.action(ctx, "retrieveUserQuotaSummary", "RetrieveUserQuotaSummaryRequest",
		controlPrefix+"RetrieveUserQuotaSummaryResponse", body)
	if err != nil {
		return nil, fmt.Errorf("retrieve quota summary: %w", err)
	}
	result := normalizeQuotaSummary(decoded)
	result["fetched_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	return result, nil
}

func normalizeQuotaSummary(decoded protocol.Object) protocol.Object {
	groupsRaw := array(decoded["groups"])
	groups := make([]any, 0, len(groupsRaw))
	for _, rawGroup := range groupsRaw {
		group := object(rawGroup)
		bucketsRaw := array(group["buckets"])
		buckets := make([]any, 0, len(bucketsRaw))
		for _, rawBucket := range bucketsRaw {
			bucket := object(rawBucket)
			item := protocol.Object{
				"id":           str(bucket["bucketId"]),
				"display_name": str(bucket["displayName"]),
				"window":       str(bucket["window"]),
				"disabled":     truth(bucket["disabled"]),
			}
			if value, ok := bucket["remainingFraction"]; ok {
				item["remaining_fraction"] = value
				if number, ok := value.(float64); ok {
					// ProtoJSON prints the shortest decimal for a float32; restore
					// its exact value before applying the native TUI's %.2f format.
					fraction := float64(float32(number))
					item["remaining_fraction"] = fraction
					if !math.IsNaN(fraction) && !math.IsInf(fraction, 0) {
						item["remaining_percent"] = fraction * 100
						item["remaining_percent_display"] = fmt.Sprintf("%.2f", fraction*100)
					}
				}
			}
			if value, ok := bucket["remainingAmount"]; ok {
				// ProtoJSON encodes int64 as a decimal string. Preserve it to
				// avoid rounding large count balances in JavaScript clients.
				item["remaining_amount"] = value
			}
			if value, ok := bucket["resetTime"]; ok {
				item["reset_time"] = value
			}
			if value, ok := bucket["description"]; ok {
				item["description"] = value
			}
			// Native mapQuotaSummary preserves each bucket in server order.
			// Equal window labels do not make different bucket IDs ambiguous.
			buckets = append(buckets, item)
		}
		item := protocol.Object{"display_name": str(group["displayName"]), "buckets": buckets}
		if value, ok := group["description"]; ok {
			item["description"] = value
		}
		groups = append(groups, item)
	}
	result := protocol.Object{"groups": groups}
	for _, key := range []string{"description", "modelAvailabilities", "bankedResets"} {
		if value, ok := decoded[key]; ok {
			result[key] = value
		}
	}
	return result
}
