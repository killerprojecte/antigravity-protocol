# Historical CLI 1.5.28 transport evidence

The current protocol baseline is CLI 1.5.30. See [the 1.5.30 update](AUDIT_1.5.30.md)
for its User-Agent construction, complete schema extraction and fresh transport
comparison. The results below remain the original 1.5.28 measurements.

The optional native build matches the **captured stable TLS ClientHello fields**
of the supplied Antigravity CLI 1.5.28 Linux/amd64 executable. In an isolated
request-replay experiment, all 15 compared HTTP request lines/ordered headers and
all 15 wire bodies also matched byte for byte, including the compressed inference
body. This is a bounded transport result. It does not establish that Google's
servers cannot distinguish two agents.

The ordinary Go build retains application-protocol compatibility and uses its
compiler's TLS implementation. The audited Go 1.27.5 build has two visible TLS
differences from the reference. Use the native build when reproducing the
audited transport profile is required.

## Results

Audit date: 2026-12-11. The original executable's SHA-256 is
`ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16`.
Its embedded Go build string is:

```text
go1.28-20261207-RC00 cl/1038649476 +747bcf6f41
X:fieldtrack,boringcrypto,nogolistexportnewformat,noruntimecgopurego
```

| Observation | Ordinary Go 1.27.5 | Pinned native profile |
|---|---:|---:|
| Raw request line and ordered HTTP header bytes | 15/15 equal | 15/15 equal |
| Raw request body bytes, with identical decoded input | 15/15 equal | 15/15 equal |
| Compressed inference body | 7,830 bytes; equal | 7,830 bytes; equal |
| OAuth/control-plane/inference ALPN | `http/1.1`; equal | `http/1.1`; equal |
| ClientHello cipher suites, groups, signature algorithms, key-share shapes | Equal | Equal |
| ECH GREASE extension `65037` | Missing | Present; matching position and length |
| Certificate signature algorithms extension `50` | Extra extension | Absent, matching original |
| All extracted stable ClientHello fields | **Different** | **Equal** |

The machine-readable audit is
[transport-parity-1.5.28.json](../internal/wire/testdata/transport-parity-1.5.28.json).
It contains per-request hashes and lengths, ordered header names, normalized TLS
profiles, toolchain provenance, and explicit exclusions. It contains no raw
authorization headers, OAuth form secrets, or original system-prompt text.

The reference ClientHello fixture used by the build gate is
[native-tls-clienthello.json](../internal/wire/testdata/native-tls-clienthello.json).

### What was compared

The original executable ran with synthetic expired consumer credentials in a
new network namespace containing only loopback. Synthetic OAuth, discovery,
model, and inference services terminated its HTTPS requests. The fixture server
advertised both `h2` and `http/1.1`; the reference OAuth and shared inference
transport offered only `http/1.1`.

The replay helper sent the recorded decoded bodies through the production
`wire.Client.do` and `wire.NewTransport` code. Its OAuth request used the same
Go HTTP transport and form request construction. It reproduced token refresh,
control-plane request paths, and the inference request as **transport inputs**.
The production request builders and production startup scheduler were not the
source of those replay inputs.

This distinction matters: equality of a replayed body proves serialization and
compression for that input. It does not prove that converting an arbitrary
OpenAI Responses request produces the original CLI's body, system prompt, tool
set, trajectory, or scheduling behavior.

The stable TLS comparison includes record/legacy versions, session ID length,
ordered cipher suites, ordered extension types and lengths, SNI, supported
groups and signature algorithms, ALPN, supported versions, key-share groups and
lengths, and fixed extension payloads. For ECH GREASE it includes the KDF and
encapsulated-key/payload lengths.

Random bytes, session IDs, ephemeral public keys, ECH config IDs, and encrypted
GREASE payload bytes are excluded. The native implementation randomly selects
ECH AEAD IDs 1, 2, or 3; observed counts are reported separately. Equality does
not require two independent connections to choose the same random value.

## Why the toolchain changes the result

The reference's public Go commit suffix resolves to
[`747bcf6f41386dd1d2338bb8a0aad2301cc614b9`](https://go.googlesource.com/go/+/747bcf6f41386dd1d2338bb8a0aad2301cc614b9).
That revision includes the upstream ECH GREASE implementation and the removal
of the default certificate-signature extension. The relevant sources are
[`handshake_client.go`](https://go.googlesource.com/go/+/747bcf6f41386dd1d2338bb8a0aad2301cc614b9/src/crypto/tls/handshake_client.go),
[`ech.go`](https://go.googlesource.com/go/+/747bcf6f41386dd1d2338bb8a0aad2301cc614b9/src/crypto/tls/ech.go),
and the
[`GODEBUG` table](https://go.googlesource.com/go/+/747bcf6f41386dd1d2338bb8a0aad2301cc614b9/src/internal/godebugs/table.go).

Go preserves some historical runtime defaults according to the module's Go
version. This repository keeps its ordinary `go.mod` compatible with the stable
toolchain. Compiling that file with a development Go compiler alone would retain
the old TLS defaults. The native script creates a temporary alternate module
file with `godebug default=go1.28`, then compiles with
`GOEXPERIMENT=boringcrypto` and `CGO_ENABLED=1`.

The source archive is pinned to the exact commit and SHA-256:

```text
URL: https://codeload.github.com/golang/go/tar.gz/747bcf6f41386dd1d2338bb8a0aad2301cc614b9
SHA256: dea9e3f6f62e5ef5640ebd32257ccbf395d120a8c898253d7176a0e2d48eca93
```

This is an unreleased Go development revision. It is not the complete Google
internal compiler build: the original also identifies an internal changelist
and additional experiments. The captured equality is the evidence for the
profile; the shared public commit alone is not proof of complete equivalence.

## Build and verify

The native build requires a Linux/amd64 host, an installed Go 1.26 or newer
bootstrap compiler, Python 3, Bash, and a C toolchain. Its reference cipher order
assumes an AES-capable host, as used for the original capture. The build script
downloads and verifies the pinned source, builds Go in a cache directory, and
leaves the installed system Go unchanged.

```sh
AGP_GO=/path/to/go/bin/go scripts/build-native.sh

# Run all Go tests with the native TLS gate enabled.
AGP_GO=/path/to/go/bin/go scripts/build-native.sh test
```

The default output is
`dist/antigravity-protocol-linux-amd64-native`. `AGP_NATIVE_OUTPUT` overrides it.
`AGP_NATIVE_CACHE_DIR` overrides the source/compiler cache; by default it is
`$XDG_CACHE_HOME/antigravity-protocol/native-go`, or
`$HOME/.cache/antigravity-protocol/native-go` when XDG_CACHE_HOME is unset.
`AGP_NATIVE_JOBS` limits parallel compilation and defaults to 4.
If `AGP_GO` is unset, the script uses `GOROOT_BOOTSTRAP/bin/go` when supplied,
then `go` from PATH. No source revision is resolved dynamically during a build.

`AGP_NATIVE_VERSION`, `AGP_NATIVE_GIT_COMMIT`, and `AGP_NATIVE_BUILD_DATE` set
the executable's version metadata. Defaults are `dev-native`, `unknown`, and an
empty build date. Use a whitespace-free RFC 3339 timestamp for the build date.

`TestNativeTLSProfile` opens a loopback listener, obtains a real ClientHello
from the compiled transport, and compares the stable fields with the original
fixture. It runs before the script produces a binary. It requires neither the
original CLI nor Google credentials. Ordinary tests skip this optional gate
unless `AGP_EXPECT_NATIVE_TLS=1` is set.

The native executable uses CGO and may depend on the build distribution's C
runtime. A container build with a compatible runtime is useful for portability.
Changing `GODEBUG`, CPU capabilities, TLS configuration, or the transport can
change the emitted profile; rerun the gate after such changes.

## Reproduce the original/replay experiment

This optional experiment additionally requires the original 1.5.28 executable,
Linux user/network namespaces, `unshare`, `bubblewrap`, and the Python
`cryptography` package. Raw output is an analysis intermediate: although account
credentials are synthetic, it includes original request bodies and the public
installed-client form values embedded in the executable. Keep raw captures
outside the repository and publish only the comparison report.

```sh
PARITY_WORK=$(mktemp -d)
ORIGINAL_AGY=/absolute/path/to/antigravity

unshare --user --map-root-user --net python3 scripts/parity/capture.py \
  --target "$ORIGINAL_AGY" --out "$PARITY_WORK/original" \
  --expired --quiet --env AGY_GZIP_REQUEST_MIN_BYTES=1 \
  -- --print 'Return FIXTURE_OK.' --model gemini-3-pro-high \
     --output-format stream-json

AGP_NATIVE_OUTPUT="$PARITY_WORK/native-probe.test" scripts/build-native.sh probe
mkdir -p "$PARITY_WORK/native/workspace"
cp "$PARITY_WORK/original/requests-raw.json" "$PARITY_WORK/native/workspace/replay.json"

unshare --user --map-root-user --net python3 scripts/parity/capture.py \
  --target "$PARITY_WORK/native-probe.test" --out "$PARITY_WORK/native" \
  --quiet --env AGP_TRANSPORT_CAPTURE_INPUT=/work/replay.json \
  -- --test.run=TestTransportCaptureHelper

python3 scripts/parity/compare.py "$PARITY_WORK/original" "$PARITY_WORK/native" \
  --native-go-version 'go1.28-20261207-RC00 +747bcf6f41; see original build metadata' \
  --gateway-go-version '747bcf6f41386dd1d2338bb8a0aad2301cc614b9; boringcrypto; Go1.28 defaults' \
  --out "$PARITY_WORK/comparison.json"
```

The server checks that its namespace has only loopback and no external routes.
The replay helper independently disables proxies and dials only resolved
loopback addresses. It does not follow redirects.

## Remaining limits

The fixture server closes every response connection. Connection reuse,
resumption, HelloRetryRequest, live-server certificate selection, proxy behavior,
TCP packet patterns, and timing distributions were not established. The
ClientHello reader handles the first complete TLS record emitted by this
profile; it is not a general packet analyzer.

The native capture also includes userinfo requests and telemetry handshakes;
those are outside the replay helper's 15-request comparison. Separate Google
telemetry transport offered HTTP/2 in the capture. Reproducing an inference
transport does not reproduce all original background traffic.

The experiment used synthetic services and no real Google account. It does not
observe Google's server-side checks or prove equivalence of login/account
history, subscription state, model execution, tool behavior, or subagent
orchestration. Protocol compatibility, this measured transport profile, and
complete agent behavior are separate claims and require separate evidence.
