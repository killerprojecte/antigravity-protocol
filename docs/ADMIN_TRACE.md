# Admin quota and connection trace

The dashboard's Accounts table fetches quota summaries from
`POST /v1internal:retrieveUserQuotaSummary` for each logged-in account. The
response exposes the Gemini and third-party (Claude/GPT) shared 5-hour and
weekly buckets, remaining percentages, and reset times. A quota fetch error is
shown per account and does not block account management.

Connection tracing is disabled by default. In the dashboard, select **Start
trace** to begin a temporary capture interval. Every accepted
`POST /v1/responses` request during the interval gets one file named
`000000.jsonl`, `000001.jsonl`, and so on. Each file records the inbound
Responses body, the serialized native Gemini request, each Gemini SSE data
packet (or an upstream error body), and the Responses events emitted to the
client. Request/response headers and OAuth credentials are intentionally not
captured.

Select **Stop trace & prepare ZIP**, then **Download ZIP**. The archive keeps
connection files in numeric order and includes a manifest. In-flight requests
that began during the trace interval may finish recording after trace is
stopped; download waits for their files to close.

Trace data is sensitive: it can include system prompts, user messages, tool
arguments/results, model output, and opaque reasoning signatures. The trace
directory is stored under `state_dir/traces` with owner-only permissions.
Restrict dashboard access, download archives securely, and delete trace files
from that directory when no longer needed. Trace capture is not intended to be
left enabled continuously.
