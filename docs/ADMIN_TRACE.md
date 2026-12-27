# Admin quota and connection trace

## Account quota

**账号与额度** fetches `POST /v1internal:retrieveUserQuotaSummary` with each
account's own credentials and project. Cards show **used** percentages and
reset countdowns. **额度详情** shows native remaining balances, including exact
count strings, disabled buckets and missing values. `1w`, `weekly` and `7d` are
one weekly period per bucket; distinct bucket IDs remain separate. See the
[quota audit](AUDIT_QUOTA.md) for the upstream representation.

The server samples accounts in the background and stores snapshots independently
of response retention. **刷新全部额度** and **刷新所选** bypass the upstream
cache. A refresh error is reported on the affected account. A passed reset time
requires a fresh observation; the dashboard does not assume replenishment.

**本地已计价累计** sums priced calls for the account and pool from the start
of the window to the earlier of query time and the reset boundary. Tokens
include unpriced calls. The visible page refreshes once a minute, including
when the upstream reading is cached. Compare with **用量分析** over the same
interval. Do not add overlapping short and weekly windows.

The progress bar uses the upstream percentage, not a ratio of dollar amounts.
On a drop within the same window the card shows the last confirmed percentage
alongside the new reading (`used_percent`). A second, separately timestamped
reading below the old level confirms the drop for estimation. A return to the
old level or above discards the dip. This infers replenishment from observations;
it cannot distinguish a sustained correction from a refill. Conflicting readings
for one bucket are shown in **额度详情** and excluded from calibration.

**预估周期总额** is the estimated base plus the observed refills in this cycle.
For example, a confirmed drop from 80% to 20% adds 60% of the base. **预估剩余**
is the base times the confirmed remaining fraction. The base uses the median
cost per percentage point of fully priced increases, excluding drops and their
immediate rebounds. An even sample count retains the preceding median. Until
three samples are available, the latest usable earlier cycle for the same
account, pool, bucket and duration takes precedence. Without any usable sample
the estimate stays unknown. API-equivalent costs can exceed the estimate;
local spend alone never establishes a refill.

## Usage and pricing

**用量分析** filters by account, pool and local time range. The hit rate is total
cache reads divided by total input, not an average of model rates. Unknown cache
writes are shown as a dash. Standalone search calls count separately. Only calls
metered since the upgrade appear; the gateway does not backfill old responses.

**价格与重算** shows API-equivalent USD prices per million tokens. The server
requests the public models.dev catalog at startup and hourly, retaining the last
valid snapshot on errors. Price changes trigger a resumable job for unpriced
calls. **手动重算** retries these records without changing previously priced
calls. Skipped records remain in the usage totals. Usage, aggregates, quota
history, prices and progress live in the gateway state database; deleting a
stored response does not remove its usage.

## Find a web search request

In `response finished`, `hosted_search_tool=search_web` identifies the hosted
function declared to the model, even if the model never called it. To see an
actual request, filter for `web search request` and match `response_id` to the
agent response. `search_mode=standalone` is a separate `generateContent` call;
its token counts cover only that search. `search_mode=inline` means the main
request offered `googleSearch`; it does not prove a search ran, and its usage
covers the entire request. A function declaration alone emits no search log.

CCPA logs the outbound `model`. AICode sends `experience`, not a model ID;
`catalog_model` is the catalog selection for standalone searches. When present,
`model_version` and token counts come from the upstream response.

To inspect the query, capture an interval and filter the JSONL for
`direction=gemini_request` with `metadata.search_mode` set. Read `body_text`.
Queries, prompts and results are excluded from the normal search log.

## Capture an interval

Connection tracing is disabled by default. In **网关与追踪**, select
**开始追踪** to begin a temporary capture interval. Every accepted
Responses HTTP request during the interval gets one file named `000000.jsonl`,
`000001.jsonl`, and so on, numbered when it arrives rather than when it
finishes. This includes `POST /v1/responses`, response retrieval and stream
replay, cancellation, and deletion. An HTTP request is the connection unit;
several requests reusing one TCP socket still have separate files. Authentication
and origin checks happen before capture. Invalid request bodies, validation
failures and queue rejections after authentication are included.

Each file contains ordered JSONL events with timestamps and the connection
number. Bodies are recorded as exact `body_base64` bytes and, when valid UTF-8,
also as readable `body_text`:

| Event | Captured content |
| --- | --- |
| `responses_request` | The incoming body before parsing, method, path and supported query parameters |
| `connection_context` | Response/account IDs, selected public and native model, route |
| `gemini_request` | The serialized native Gemini JSON for each HTTP attempt, actual outgoing `user_agent` and content encoding, plus `body_bytes` (JSON) and `wire_body_bytes` (HTTP payload) |
| `gemini_request_wire` | Exact compressed request bytes when gzip is used |
| `gemini_response` | Upstream HTTP status and content metadata |
| `gemini_response_chunk` | Raw upstream bytes, including SSE framing, heartbeat comments and error bodies; `attempt` and `offset` identify each chunk |
| `gemini_response_packet` | SSE data packets before model-response decoding, for easier inspection |
| `gemini_response_end` | Observed byte count, EOF state and read error |
| `gemini_transport_error` / `gemini_stream_error` | Transport or parsing failure context |
| `responses_output` | Generated Responses events, including the final state after persistence and background completion |
| `responses_http_status` / `responses_http_body` / `responses_http_end` | Status and exact bytes actually written to the downstream connection, including unary JSON, SSE and error responses |
| `connection_close` | Both the HTTP handler and any background generation have finished |

Retry, OAuth replay, compression fallback and continuation attempts remain in
the originating connection's file. Tracing observes the existing transport; it
does not change its read limits or force a cancelled stream to continue. An
upstream `eof: false` marks an early close, including native bounded draining of
401/415 responses or a client cancellation. It does not claim to capture bytes
the application never read. Oversized inbound bodies retain the permitted
prefix with `complete: false` and the size error. OAuth/token requests and
arbitrary authentication headers are not captured.

The request metadata makes the native UA and gzip behavior directly inspectable
without recording authentication headers. `wire_body_bytes` includes the gzip
wrapper when compression is used; it does not include HTTP headers or TLS
records. Retries preserve their own lengths and encoding, so a 415 fallback is
visible as an uncompressed attempt with equal JSON and wire lengths.

Select **停止追踪**. New requests stop joining the capture immediately.
Existing foreground and background requests keep recording until they finish;
the panel displays their remaining count and enables **下载 ZIP** once all
files close. Downloads attempted before that return HTTP 409 without holding
the HTTP request open. Cancelling a download cancels archive generation.

The ZIP contains connection files in numeric order and `manifest.json`, with
the interval timestamps, connection/file counts and any capture errors. File
creation or write failures are visible in both the panel and manifest; a
partial capture is not silently reported as complete. The manifest's
`complete` describes successful recording and file closure, while each
upstream event separately records whether its response reached EOF.

Refreshing or reopening the panel restores the latest stopped capture's
download button. Starting another interval keeps the previous stopped capture
available. A server restart leaves trace disabled and restores saved captures;
an interval interrupted by restart is explicitly marked incomplete.

## Administration endpoints

| Endpoint | Behavior |
| --- | --- |
| `GET /admin/quotas` | Cached quota snapshots for all signed-in accounts |
| `POST /admin/quotas/refresh` | Explicitly refresh each account's quota |
| `GET /admin/trace/status` | Current/latest interval and `last_stopped`, including active count and readiness |
| `POST /admin/trace/start` | Start a new temporary interval |
| `POST /admin/trace/stop` | Stop admitting new connections and retain the interval |
| `GET /admin/trace/download/{session_id}` | Download a stopped, fully closed interval as ZIP |

All endpoints use the gateway authentication policy. Mutations additionally
require `X-Agp-Admin: 1`, as with other administration operations.

Trace data is sensitive: it can include system prompts, user messages, tool
arguments/results, model output, and opaque reasoning signatures. The trace
directory is stored under `state_dir/traces` with owner-only permissions.
Restrict dashboard access, download archives securely, and delete trace files
from that directory when no longer needed. Trace capture is not intended to be
left enabled continuously.
