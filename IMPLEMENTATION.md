# Implementation boundaries

This repository implements a local OpenAI Responses gateway pinned to the
observed Antigravity CLI 1.6.4 protocol. OpenCode/Pi own client tools and agent
orchestration. No embedded original agent system prompt is copied.

Shared Go contract: `internal/protocol/types.go`. Use `Object` (map[string]any)
for native ProtoJSON, retaining signatures without decoding their contents.

Package responsibilities:

- `internal/auth`: OAuth, PKCE, consumer/unified scopes, encrypted account store,
  refresh, login callback/manual paste, credentials implementation.
- `internal/wire`: native CCPA/AICode builders, headers/transport, control plane,
  model catalog, SSE parsing, error/retry/continuation, schema validation.
- `internal/responses`: Responses input and output mapping, lifecycle SSE events,
  tool argument deltas, reasoning opaque state, native tool round trips.
- `cmd`, `internal/gateway`, `internal/config`, `internal/state`: runnable CLI,
  HTTP service, configuration, encrypted response/session persistence and
  bounded task management.

All packages use context cancellation. Tokens never appear in error messages or
logs. HTTP tests use local fake OAuth/control-plane/inference endpoints.

Inference runs through `Credentials -> wire.Backend -> responses.Stream`.
Requests are admitted before JSON decoding, with separate limits for queued and
active inference. Native history and signed turns are retained separately from
the public Responses view. Terminal SSE events are held until durable state is
committed; continuation starts from the exact native history. Client tools run outside the gateway. The gateway handles hosted web search
and returns its summary to the agent.
