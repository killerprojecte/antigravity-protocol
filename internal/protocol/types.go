// Package protocol contains the shared native protocol boundary. It deliberately
// preserves opaque signatures and extension fields instead of normalizing them.
package protocol

import (
	"context"
	"encoding/json"
)

type Object = map[string]any

type Identity struct {
	ID        string `json:"id"`
	Email     string `json:"email,omitempty"`
	Track     string `json:"track"`
	Unified   bool   `json:"unified,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	// QuotaProject records a project imported from the original token file.
	// Control-plane discovery must not promote a body project to this header.
	QuotaProject string `json:"quota_project,omitempty"`
	Region       string `json:"region,omitempty"`
	UserTier     string `json:"user_tier,omitempty"`
	// EntitlementUserTier is deliberately separate from LoadCodeAssist's
	// current/paid tier. Native CLI GetEntitlement has its own source chain.
	EntitlementUserTier string `json:"entitlement_user_tier,omitempty"`
}

// Credentials implementations serialize refreshes. Token persists base-token
// rotation; ScopedToken follows native named scopes without changing stored base
// credentials. InvalidateToken only invalidates the supplied old token.
type Credentials interface {
	Token(context.Context) (string, error)
	ScopedToken(context.Context, []string) (string, error)
	InvalidateToken(string)
	Identity() Identity
	UpdateIdentity(context.Context, Identity) error
}

type Model struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name,omitempty"`
	Aliases               []string `json:"aliases,omitempty"`
	ModelEnum             string   `json:"model_enum,omitempty"`
	SupportsThinking      bool     `json:"supports_thinking"`
	ThinkingLevel         int      `json:"thinking_level,omitempty"`
	ThinkingBudget        int      `json:"thinking_budget,omitempty"`
	MinimumThinkingBudget int      `json:"minimum_thinking_budget,omitempty"`
	MaxOutputTokens       int      `json:"max_output_tokens,omitempty"`
	MaxInputTokens        int      `json:"max_input_tokens,omitempty"`
	IsGemini              bool     `json:"is_gemini"`
	Raw                   Object   `json:"raw,omitempty"`
}

type GenerateRequest struct {
	Model             Model
	Contents          []Object
	SystemInstruction Object
	Tools             []Object
	ToolConfig        Object
	HostedSearchName  string // Internal function handled by the gateway, never a client tool.
	GenerationConfig  Object
	Labels            map[string]string
	ConversationID    string
	TrajectoryID      string
	RootCascadeID     string
	ParentCascadeID   string
	SubagentType      string
	Step              int32
	Invocation        int32
	RequestType       string
	EnableCredits     bool
}

type Usage struct {
	InputTokens      int64  `json:"input_tokens"`
	CachedTokens     int64  `json:"cached_tokens"`
	CacheWriteTokens *int64 `json:"-"` // Subset of InputTokens; nil when not reported.
	OutputTokens     int64  `json:"output_tokens"`
	ReasoningTokens  int64  `json:"reasoning_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
}

type Candidate struct {
	Index             int
	Parts             []Object
	FinishReason      string
	GroundingMetadata Object
}

// Chunk is one upstream data event. Usage is a cumulative snapshot, not a delta.
type Chunk struct {
	Candidates   []Candidate
	Usage        *Usage
	ResponseID   string
	ModelVersion string
	RoutedModel  string // Actual model used for accounting; separate from public aliases.
	Raw          Object
}

type Backend interface {
	Models(context.Context) ([]Model, error)
	Generate(context.Context, *GenerateRequest, func(Chunk) error) (*Usage, error)
}

// Error carries actionable upstream status without exposing OAuth credentials.
type Error struct {
	Status       int
	Code         string
	Message      string
	RetryAfter   string
	NonRetryable bool // A structured rejection overrides a transient HTTP status.
}

func (e *Error) Error() string { return e.Message }

func Clone[T any](value T) T {
	data, _ := json.Marshal(value)
	var copy T
	_ = json.Unmarshal(data, &copy)
	return copy
}
