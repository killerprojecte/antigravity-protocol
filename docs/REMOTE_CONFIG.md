# Native remote configuration

The gateway uses Antigravity CLI 1.5.30's remote configuration protocol for
account-wide Gzip and configuration routing. A consumer account initially reads
CCPA `listExperiments`; the original `use-aicode-mendel` flag can move subsequent
configuration requests to AICode `fetchConfig`. Configuration changes apply to
later requests in the same process.

The default Gzip setting is **automatic**. An omitted or `null` JSON
`gzip_min_bytes` is represented internally by `nil`. Its initial effective
threshold is `0`; the remote `gzip-request-min-bytes` integer then controls
compression. The compression level remains the native fixed
`gzip.DefaultCompression` (`-1`, Go level **6**).

This implementation applies three remote controls:

| Native flag | Value type | Applied behavior |
|---|---|---|
| `gzip-request-min-bytes` | `intValue` | Minimum uncompressed body size for conditional request Gzip |
| `use-aicode-mendel` | `boolValue` | Select AICode or CCPA as the configuration source for eligible consumer accounts |
| `use-aicode-preprod-endpoint` | `boolValue` | Select the native preprod AICode configuration endpoint when the CCPA base also selects preprod |

The explicit inference `route` remains `ccpa` or `aicode` as configured by the
user. Downloading `enable-inference-traffic-migration`, shadow-call flags, or
other known typed values does not enable those features in the gateway.

## Configuration priority and upgrades

The effective Gzip threshold uses this priority:

1. A valid `AGY_GZIP_REQUEST_MIN_BYTES` environment value.
2. An explicit, non-null JSON `gzip_min_bytes` value.
3. The latest successful remote `gzip-request-min-bytes.intValue`.
4. `0` if no valid remote integer is present.

The environment value is trimmed and parsed as a signed decimal integer.
An empty or invalid environment value falls through to JSON or remote
configuration. Negative thresholds clamp to zero. A positive threshold permits
compression only when the native endpoint, body size, minimum savings, and
HTTP 415 state also permit it; see [request Gzip](GZIP.md).

The shipped example configurations omit the local threshold. To follow remote
updates, either omit the key or use:

```json
{
  "gzip_min_bytes": null
}
```

**Existing JSON `0` and `1` are both overrides.** An old `0` keeps compression
disabled; an old `1` keeps its local one-byte threshold even if the remote
account sends `0` or a higher threshold. Remove the key or set it to `null`, and
remove a valid environment override, to follow remote changes. JSON `null`
cannot defeat an environment override.

A local override remains available when intended:

```sh
# Use a one-byte threshold while retaining all native eligibility/savings rules.
AGY_GZIP_REQUEST_MIN_BYTES=1 ./antigravity-protocol serve

# Disable request Gzip locally.
AGY_GZIP_REQUEST_MIN_BYTES=0 ./antigravity-protocol serve
```

Remote polling continues with an explicit local Gzip override, because the
configuration source has its own remote routing flags. The internal explicit
static/offline `SkipDiscovery` mode starts no configuration worker; its Gzip
threshold stays zero unless an override is supplied.

## Requests and typed responses

### Initial CCPA path

The configuration request is:

```http
POST /v1internal:listExperiments
Content-Type: application/json
```

With an available provider project, the body is `{"project":"PROJECT_ID"}`.
Without one, it is `{}`. This request adds no IDE metadata. The CCPA path uses
the existing native provider/discovery project rules. An explicitly selected
AICode inference route still starts configuration through CCPA and uses only
the original imported project source; a license response does not invent a
CCPA project.

A supported response can contain:

```json
{
  "experimentIds": [1234],
  "flags": [
    {"name": "gzip-request-min-bytes", "intValue": "1024"},
    {"name": "use-aicode-mendel", "boolValue": true}
  ]
}
```

Responses are decoded with the [pinned 1.6.2 descriptors](../internal/wire/schema/README.md) and ProtoJSON rules.
The snapshot preserves known typed flags and experiment IDs; it discards
unknown protobuf fields. An `intValue` may be a JSON integer or its decimal
string representation, and is canonicalized before use. `stringValue: "1"`
is a different oneof and never becomes an integer threshold.

### AICode path

When the account's remote selector enables AICode configuration, the request is:

```http
GET /v1alpha:fetchConfig
```

The GET has an empty body and no application-added `Content-Type`. It uses the
same native application User-Agent and authenticated transport. After the
provider sets its normal headers, the configuration request sets
`X-Goog-User-Project` to nonempty `AICODE_DEV_PROJECT`, or removes that header
when the environment value is empty. The ordinary imported quota-project
snapshot and `quota_project` override do not populate this particular GET.

The response type is `google.gca.aicode.v1main.FetchConfigResponse`. The
configuration adapter extracts:

```json
{
  "experimentConfig": {
    "enabledExperimentIds": [1234],
    "experimentFlags": [
      {"name": "use-aicode-mendel", "boolValue": true},
      {"name": "gzip-request-min-bytes", "intValue": "1024"}
    ]
  }
}
```

A successful AICode response replaces the effective flag snapshot. The adapter
does not synthesize `use-aicode-mendel=true`: if the successful response removes
that boolean, the next configuration poll returns to CCPA.

## Refresh, failures, and route handoff

Each account backend owns one worker and one immutable published snapshot. The
worker starts when the prepared account is first used for discovery/inference,
performs an immediate attempt, and refreshes every **60 seconds**. A generation
or catalog caller waits for the first attempt to finish. For Responses requests,
model validation can finish and SSE can open while the attempt runs. Generation
still waits before sending inference. The attempt need not
succeed before the caller proceeds; without a successful remote value or a
local override, Gzip remains disabled.

Concurrent refresh callers share the active attempt. Canceling an individual
waiter ends its wait without canceling a shared account refresh. Account
replacement, account removal, backend close, and server shutdown cancel the
worker and its outstanding configuration HTTP work. The existing explicit
model-refresh action also requests a remote configuration refresh. When it
starts a new refresh, that action bypasses the 30-second AICode cache; callers
that join an active refresh share that attempt. A configuration failure retains
the last successful snapshot and does not itself make model refresh fail.

| Result | Snapshot behavior |
|---|---|
| Successful response with valid flags | Replace the previous flags and experiment IDs |
| Successful response with no flags | Publish an empty snapshot; Gzip becomes zero without a local override |
| Successful response with a missing or wrong-oneof Gzip flag | Effective Gzip threshold is zero |
| Negative Gzip integer | Effective threshold is zero |
| Duplicate flag names | Last occurrence wins the effective name map |
| HTTP/network failure or malformed ProtoJSON, including an invalid integer | Preserve the previous successful snapshot |
| Obsolete response from a prior credential epoch | Reject the response; it cannot publish flags or scope cooldown for the new credentials |

The consumer migration path retains the original timing distinctions:

| Operation | Budget / cache |
|---|---|
| Normal CCPA `listExperiments` | No fixed deadline observed at this layer in the CLI. The gateway caps a shared poll at 60 seconds so a stalled request cannot block future polls. |
| First CCPA-to-AICode handoff | `1.5 seconds - time already spent in that CCPA attempt` |
| Normal AICode configuration attempt | 10 seconds |
| Valid AICode configuration cache | 30 seconds |
| Lazy token-refresh configuration poll | 10 seconds, asynchronously scheduled and coalesced |

After CCPA succeeds, an eligible consumer account can immediately hand off to
AICode in the same poll if the first matching `use-aicode-mendel` declaration
is `boolValue: true`, the poll has not attempted AICode yet, no scope cooldown
applies, and the handoff has time remaining. The first-match rule is specific to this
handoff check; the effective snapshot uses the last duplicate.

The handoff latch permits one such initial attempt per credential/cache state.
If CCPA has already used the 1.5-second budget, the successful CCPA result is
kept without the immediate GET. If the handoff GET fails, its already obtained
CCPA response is retained for that round. Once the current snapshot selects
AICode, later polls try AICode first and fall back to CCPA on failure. A single
poll makes at most one AICode attempt, preventing a fallback response from
starting an AICode/CCPA loop.

The 30-second AICode cache combines concurrent refresh work. An expired cache
entry is not returned as a successful result when its refresh fails: the
error reaches the CCPA fallback path. A successful empty AICode experiment
configuration is a valid replacement, not a reason to reuse old flags.

## Endpoint selection

For AICode configuration, endpoint priority is:

1. An explicit `aicode_url`, overridden by `AICODE_ENDPOINT_URL` through normal
   configuration loading; trailing slash characters are removed.
2. If the CCPA base, after removing trailing slashes, is exactly
   `https://preprod-daily-cloudcode-pa.sandbox.googleapis.com` and the effective
   `use-aicode-preprod-endpoint` flag is true, use
   `https://preprod-aicode.sandbox.googleapis.com`.
3. Otherwise use `https://aicode.googleapis.com`.

The selected base is followed by `/v1alpha:fetchConfig`. The separate native
`use-aicode-jetski-endpoint` switch does not participate in this configuration
URL resolver. Neither selector changes the user's inference `route`.

## Credentials and missing-scope recovery

Native AICode configuration migration applies to `personal_consumer` auth mode.
Legacy consumer and Unified consumer accounts both qualify; it is not gated on
`Unified=true`. This does not add enterprise BAIC routing for business/GCP
accounts.

The specific missing-scope HTTP case is status **403** with the case-sensitive
text `ACCESS_TOKEN_SCOPE_INSUFFICIENT` in the response body. It places AICode
configuration in a **one-hour** cooldown and uses CCPA meanwhile. Other 403
responses do not automatically become that scope condition.

A token change advances the authentication epoch, clears the AICode response
cache, clears scope cooldown, and resets the initial handoff latch. It also
removes exactly the original registered credential-sensitive flag names:

- `enable-inference-traffic-migration`
- `use-aicode-mendel`
- `disable-ccpa-admin-controls`

The other published flags, including Gzip and preprod selection, remain until a
successful replacement. Removing a flag from this snapshot does not imply that
the gateway implements its corresponding native runtime feature. Configuration
responses and scope-rejection results are fenced against the current epoch, so
a delayed old-token response cannot overwrite new-token state. Lazy token
refresh requests a new asynchronous poll; overlapping notifications coalesce
instead of recursively waiting inside an active poll.

## Evidence and implementation boundary

The original executable is CLI **1.5.30**, SHA-256
`54665b3dac7445b08a0c2807e6db12de03ff5872e3d3adb59f8a0a8b1ead9c78`.
Two complementary evidence files are retained:

- [Native dynamic fixtures](../internal/wire/testdata/native-remote-config-1.5.30.json):
  unmodified original binary, synthetic identity, loopback-only network,
  and no `AGY_GZIP_REQUEST_MIN_BYTES` override. Cases cover integer forms,
  zero/negative/missing/wrong-type values, duplicate names, HTTP/parse failures,
  CCPA-to-AICode migration, unknown fields, and AICode failure fallback.
- [Static binary locations](evidence/native-remote-config-static-1.5.30.json):
  original binary hash, exact function addresses, timer/cache constants,
  headers, endpoint precedence, scope cooldown, and credential reset rules.

In the same-process hot-update capture, the first two inference requests used
Gzip. A remote refresh at approximately 59.875 seconds changed the integer to
zero; the tool continuation at 65.257 seconds sent plain JSON. This verifies
an active original 60-second timer and a later request consuming its update.
Fixture hashes and byte lengths are retained; private traces and real tokens
are excluded. Individual fixture bodies differ, so their compressed sizes are
not a compression-level comparison.

The dynamic evidence includes response objects that can be supplied to
`scripts/parity/capture.py --fixture-response` with the pinned original target
and the isolated capture setup described in
[TRANSPORT_PARITY.md](TRANSPORT_PARITY.md#reproduce-the-originalreplay-experiment).
Use the evidence's `reproduce` and `harness_extension` fields for the ordinary
and delayed tool-loop scenarios. Do not add a local Gzip override when checking
the remote-controlled cases.

The original Mendel cache polls experiments and available models concurrently
in one round and merges model-specific experiments for its agent runtime. This
gateway retains its existing model-catalog cache and uses a separate global
configuration worker. It does not implement the original model experiment
executor, shadow traffic, automatic inference migration, enterprise BAIC
configuration, telemetry upload policy, remote-agent features, or shared gRPC
dialer. Preserving known typed flags is separate from applying their semantics.
Real account experiment assignments and service eligibility remain upstream
behavior; the fixtures establish the client paths and state transitions.
