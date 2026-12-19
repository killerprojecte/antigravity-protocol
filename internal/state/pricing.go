package state

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	bolt "go.etcd.io/bbolt"
)

// Cost fields are in USD per million tokens. Absent cache rates are not free.
type PriceRates struct {
	Input     float64  `json:"input"`
	Output    float64  `json:"output"`
	Read      *float64 `json:"cache_read"`
	Write     *float64 `json:"cache_write"`
	Reasoning *float64 `json:"reasoning,omitempty"`
}

type PriceTier struct {
	Tier struct {
		Type string `json:"type"`
		Size int64  `json:"size"`
	} `json:"tier"`
	PriceRates
}

type ModelPrice struct {
	Model string `json:"model"`
	PriceRates
	Tiers []PriceTier `json:"tiers,omitempty"`
}

func modelSlug(model string) string {
	id := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(id, "anthropic/claude-"):
		return strings.TrimPrefix(id, "anthropic/")
	case strings.HasPrefix(id, "google/gemini-"):
		return strings.TrimPrefix(id, "google/")
	case strings.HasPrefix(id, "models/gemini-"):
		return strings.TrimPrefix(id, "models/")
	case strings.HasPrefix(id, "chat-gemini-"):
		return strings.TrimPrefix(id, "chat-")
	}
	return id
}

func ModelPool(model string) string {
	id := modelSlug(model)
	switch {
	case id == "claude" || strings.HasPrefix(id, "claude-"):
		return "Claude"
	case id == "gemini" || strings.HasPrefix(id, "gemini-"):
		return "Gemini"
	default:
		return "Unknown"
	}
}

// Selector aliases mirror the native catalog. Never substitute a different
// generation or an unrelated provider just because its model name is similar.
func priceAliases(model string) []string {
	id := modelSlug(model)
	ids := []string{id}
	if ModelPool(id) == "Claude" {
		id = strings.ReplaceAll(id, ".", "-")
	}
	id = strings.TrimSuffix(id, "-effort")
	for _, suffix := range []string{"-extra-low", "-none", "-low", "-medium", "-high", "-xhigh", "-max", "-thinking"} {
		if strings.HasSuffix(id, suffix) {
			id = strings.TrimSuffix(id, suffix)
			break
		}
	}
	id = strings.TrimSuffix(id, "-tiered")
	switch id {
	case "gemini-3-flash-agent":
		id = "gemini-3.5-flash"
	case "gemini-pro-agent":
		id = "gemini-3.1-pro"
	}
	if id != ids[0] {
		ids = append(ids, id)
	}
	switch id {
	case "gemini-3.1-pro", "gemini-3-pro", "gemini-3-flash":
		ids = append(ids, id+"-preview")
	}
	return ids
}

func (r PriceRates) valid() bool {
	if !(r.Input > 0 && r.Output > 0) {
		return false
	}
	for _, v := range []*float64{r.Read, r.Write, r.Reasoning} {
		if v != nil && *v < 0 {
			return false
		}
	}
	return true
}

func parsePrices(data []byte) ([]ModelPrice, error) {
	type provider struct {
		Models map[string]struct {
			Cost *struct {
				PriceRates
				Tiers  []PriceTier `json:"tiers"`
				Legacy *PriceRates `json:"context_over_200k"`
			} `json:"cost"`
		} `json:"models"`
	}
	var catalog struct{ Anthropic, Google provider }
	if err := json.Unmarshal(data, &catalog); err != nil {
		return nil, errors.New("invalid models.dev catalog")
	}
	var prices []ModelPrice
	for pool, p := range map[string]provider{"Claude": catalog.Anthropic, "Gemini": catalog.Google} {
		before := len(prices)
		for id, m := range p.Models {
			if ModelPool(id) != pool || id != modelSlug(id) || strings.HasPrefix(id, "gemini-embedding-") || m.Cost == nil {
				continue
			}
			c := m.Cost
			if !c.valid() {
				return nil, errors.New("invalid models.dev token rates")
			}
			price := ModelPrice{Model: id, PriceRates: c.PriceRates}
			for _, tier := range c.Tiers {
				if tier.Tier.Type != "context" {
					continue
				}
				if tier.Tier.Size <= 0 || !tier.valid() {
					return nil, errors.New("invalid context tier")
				}
				price.Tiers = append(price.Tiers, tier)
			}
			if len(price.Tiers) == 0 && c.Legacy != nil {
				if !c.Legacy.valid() {
					return nil, errors.New("invalid context rates")
				}
				tier := PriceTier{PriceRates: *c.Legacy}
				tier.Tier.Type, tier.Tier.Size = "context", 200000
				price.Tiers = append(price.Tiers, tier)
			}
			sort.Slice(price.Tiers, func(i, j int) bool { return price.Tiers[i].Tier.Size < price.Tiers[j].Tier.Size })
			for i := 1; i < len(price.Tiers); i++ {
				if price.Tiers[i].Tier.Size == price.Tiers[i-1].Tier.Size {
					return nil, errors.New("duplicate context tier")
				}
			}
			prices = append(prices, price)
		}
		if len(prices) == before {
			return nil, errors.New("incomplete models.dev catalog")
		}
	}
	sort.Slice(prices, func(i, j int) bool { return prices[i].Model < prices[j].Model })
	return prices, nil
}

func (s *Store) priceUsage(tx *bolt.Tx, r *usageRecord) error {
	b := tx.Bucket(usagePrices)
	r.Unpriced = "model_not_found"
	for _, id := range priceAliases(r.Model) {
		key := sessionIndexKey("price", id)
		data := b.Get(key)
		if data == nil {
			continue
		}
		var price ModelPrice
		if err := s.openUsage(usagePrices, key, data, &price); err != nil {
			return err
		}
		rate := price.PriceRates
		for _, tier := range price.Tiers {
			if r.Input <= tier.Tier.Size {
				break
			}
			rate = tier.PriceRates
		}
		var write int64
		if r.Write != nil {
			write = *r.Write
		}
		amount := float64(r.Input-r.Read-write)*rate.Input + float64(r.Output-r.Reasoning)*rate.Output
		reasoningRate := rate.Output
		if rate.Reasoning != nil {
			reasoningRate = *rate.Reasoning
		}
		amount += float64(r.Reasoning) * reasoningRate
		if r.Read > 0 {
			if rate.Read == nil {
				r.Unpriced = "cache_read_rate_missing"
				return nil
			}
			amount += float64(r.Read) * *rate.Read
		}
		if write > 0 {
			if rate.Write == nil {
				r.Unpriced = "cache_write_rate_missing"
				return nil
			}
			amount += float64(write) * *rate.Write
		}
		r.Cost, r.Version, r.Unpriced = amount/1e6, b.Sequence(), ""
		break
	}
	return nil
}

func versionKey(seq uint64) []byte { return binary.BigEndian.AppendUint64([]byte("version/"), seq) }

// InstallPrices validates both first-party catalogs before opening the write
// transaction. Retain old versions for audit, but index only active rates.
func (s *Store) InstallPrices(data []byte) (bool, error) {
	prices, err := parsePrices(data)
	if err != nil {
		return false, err
	}
	encoded, err := json.Marshal(prices)
	if err != nil {
		return false, err
	}
	changed := true
	err = s.db.Update(func(tx *bolt.Tx) error {
		if err := usageBuckets(tx); err != nil {
			return err
		}
		b := tx.Bucket(usagePrices)
		if err := s.putUsage(tx, usageMeta, []byte("updated"), s.opts.Now().Unix()); err != nil {
			return err
		}
		if b.Sequence() != 0 {
			key := versionKey(b.Sequence())
			previous, err := s.Unseal(string(tx.Bucket(usageMeta).Get(key)), string(usageMeta)+"/"+string(key))
			if err != nil {
				return err
			}
			if bytes.Equal(encoded, previous) {
				changed = false
				return nil
			}
			var old []ModelPrice
			if err := json.Unmarshal(previous, &old); err != nil {
				return err
			}
			for _, p := range old {
				if err := b.Delete(sessionIndexKey("price", p.Model)); err != nil {
					return err
				}
			}
		}
		seq, err := b.NextSequence()
		if err != nil {
			return err
		}
		if err := s.putUsage(tx, usageMeta, versionKey(seq), prices); err != nil {
			return err
		}
		for _, p := range prices {
			if err := s.putUsage(tx, usagePrices, sessionIndexKey("price", p.Model), p); err != nil {
				return err
			}
		}
		return s.beginReprice(tx, true)
	})
	return changed && err == nil, err
}
