# Native request gzip

The gateway enables request compression by default with `gzip_min_bytes: 1`.
Compression uses the same fixed level as Antigravity CLI 1.5.30:
`gzip.DefaultCompression` (`-1`, resolved by Go's flate implementation to level
**6**). There is no compression-level setting. Level 1 and level 9 would change
the emitted bytes and are not the native policy.

## Original 1.5.30 evidence

The original executable has SHA-256
`54665b3dac7445b08a0c2807e6db12de03ff5872e3d3adb59f8a0a8b1ead9c78`.
The observations below were checked against that executable, rather than
inferred from response `Accept-Encoding` headers:

| Native function | Observation |
|---|---|
| `gziphttp.init.func1` at `0xb235c40` | Passes `-1` to `compress/gzip.NewWriterLevel` at `0xb235c63` |
| `gziphttp.compressRequestBody` at `0xb2346c0` | Gets and returns a writer through `sync.Pool`; resets the output reference before returning it |
| `gziphttp.(*limitedBuffer).Write` at `0xb2344e0` | Bounds both output length and allocated capacity, refusing a write that exceeds the required savings |
| `CodeAssistClient.GzipRequestMinBytes` at `0xba766a0` | Reads trimmed `AGY_GZIP_REQUEST_MIN_BYTES`; valid integers override the configured field, clamped to zero; absent/invalid values use the field |
| `CodeAssistClient.SetGzipRequestMinBytes` callers | The field is updated from a Mendel snapshot and its update listener |

Fresh executions used the unmodified CLI with synthetic credentials and an
empty fixture experiment configuration in an isolated loopback-only network.
Without the environment override, the inference request was uncompressed.
With `AGY_GZIP_REQUEST_MIN_BYTES=1`, a 21,371-byte inference body became
7,832 bytes. This proves an enabled native path, **not** a universal production
default: real account experiment settings may differ.

Replaying the enabled capture through the updated native gateway transport
matched all 15 request headers and all 15 request bodies byte for byte. Its
7,832-byte gzip inference body also matched exactly after adding writer reuse
and the bounded output buffer. This comparison uses identical decoded inputs;
it does not compare the CLI agent's prompt construction with arbitrary clients.

Machine-readable observations and the exact request-body hashes are in
[native-gzip-1.5.30.json](../internal/wire/testdata/native-gzip-1.5.30.json).
Only hashes, sizes, conditions and relevant static addresses are retained;
original prompt text and credentials are excluded.

## Request behavior

- Only supported HTTPS Google CCPA/AICode inference endpoints are eligible;
  OAuth, STS, userinfo and control-plane requests remain uncompressed.
- The body must reach the positive byte threshold and must not exceed 128 MiB.
- The output must save at least `max(input_bytes / 16, 1)` bytes. An output
  buffer bounded by that requirement stops unprofitable compression early.
- Writers use the native default level and are pooled. Their request buffers
  and error state are detached/reset before reuse, including after a failed
  savings check. Returned request bytes do not share pooled output memory.
- A gzip HTTP 415 drains/closes the rejected response, retries the identical
  payload uncompressed, and disables gzip for that host in the client. The
  compressed and uncompressed attempts each retain the native OAuth replay
  opportunity. Compression does not regenerate request IDs or model input.

These rules preserve a request's decoded JSON. They do not alter the provider's
token usage or enable upstream prompt caching.

## Configuration and upgrades

The shipped examples now contain:

```json
{
  "gzip_min_bytes": 1
}
```

The existing native environment variable takes precedence:

```sh
AGY_GZIP_REQUEST_MIN_BYTES=1
```

An old configuration that explicitly contains `"gzip_min_bytes": 0` remains
an explicit off switch. Set it to `1` or use the environment override when
upgrading. Removing the field also selects the new enabled default. Custom
positive thresholds remain supported; nonpositive thresholds disable request
gzip. Response gzip negotiation is independent.

The deployment default deliberately enables a verified native capability.
The project does not invent or impersonate the CLI's remotely supplied Mendel
configuration.

## Verification

The regression suite checks configuration precedence, threshold boundaries,
incompressible fallback, concurrent writer reuse, retained output isolation,
and bounded allocations. Existing transport tests cover HTTP 415 fallback,
host disable and nested OAuth replay.

The optional isolated capture/replay procedure in
[TRANSPORT_PARITY.md](TRANSPORT_PARITY.md#reproduce-the-originalreplay-experiment)
also compares compressed wire bytes. Use the 1.5.30 executable and its matching
native toolchain when reproducing this version's result. Request gzip is
enabled explicitly in the original capture through
`--env AGY_GZIP_REQUEST_MIN_BYTES=1`.
