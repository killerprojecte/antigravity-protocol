# Admin quota and connection trace

## Account quota

The dashboard's Accounts table fetches the native CCPA quota summary from
`POST /v1internal:retrieveUserQuotaSummary` for each logged-in account, using
that account's credentials and discovered project. It preserves the server's
group names, descriptions, bucket order, window labels and reset times. Model
families and windows are not hard-coded or inferred from token usage. Two
buckets with the same window label remain separate and retain their values.

The response is decoded using the extracted original protobuf descriptors.
Percentage balances use the native float32 fraction, with the original
interactive display's two decimal places. Count balances remain exact decimal
strings and display as `N remaining`. Disabled balances display `Disabled`;
missing balances display `Quota info unavailable`; an explicit zero remains `0.00%` or
`0 remaining`. These distinctions follow the native response semantics and the
official CLI's later fix for missing/count presentation. See the executable
captures, version boundaries and source provenance in
[the quota audit](AUDIT_QUOTA.md).

Each percentage bucket has its own remaining-balance progress bar and period
label, so a 5-hour balance and weekly balance are visible separately. Known
labels are shortened for display (for example, `weekly` becomes `7d`), with the
original service label retained in the label's tooltip. Other labels remain
unchanged. Reset times show both the local date/time and a live countdown from
the server's `resetTime`; updating the countdown does not fetch new quota data.
When a reset time passes, the panel asks for a quota refresh instead of assuming
the balance is replenished. Missing, disabled and count-only balances are never
assigned an invented percentage bar.

Snapshots are cached per account for the native client's 300-second TTL.
**Refresh quotas** bypasses the cache, and concurrent refresh requests share
one upstream fetch. The panel shows each snapshot's update time. Account
management and trace controls load independently of quota requests, and errors
are displayed against the affected account. The panel does not run the CLI's
interactive streaming quota-refresh scheduler; refresh explicitly when a newer
balance is needed.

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

Connection tracing is disabled by default. In the dashboard, select **Start
trace** to begin a temporary capture interval. Every accepted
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

Select **Stop trace**. New requests stop joining the capture immediately.
Existing foreground and background requests keep recording until they finish;
the panel displays their remaining count and enables **Download ZIP** once all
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
