# Pinned native wire descriptors

The runtime embeds `antigravity-1.6.1-descriptors.pb`: the **complete recursive
dependency closure of 14 explicitly listed roots**, containing 178 descriptor
files extracted from the official Linux/amd64 Antigravity CLI **1.6.1**. All
members come from that executable. There are no handwritten message/field
additions, empty placeholder messages, or fallbacks to the previous bundle.

## Provenance

- Official archive: <https://storage.googleapis.com/antigravity-public/antigravity-cli/1.6.1-5833254750781440/linux-x64/cli_linux_x64.tar.gz>
- Archive SHA-512: `30b9f46b8d3574f6b264ea4599d98ef026e32b46e0bcb1605221d8e2796968adf7ab5e5fafefde73719bca5fc3cc481fdc2716061d0463c76961533e3ebcf2c0`
- Executable SHA-256: `93a2c733b736b700109b4efe9455e553fd97727d69f3dd3974cda0229b899a57`
- Descriptor set SHA-256: `49276c8d0d5f7e53062f6abfb1631f0ac37a4ff3b6ecf3b7aac32370e382a0a3`
- Descriptor set size: 2,033,721 bytes.
- Per-file evidence: [antigravity-1.6.1-provenance.json](antigravity-1.6.1-provenance.json).
- Comparison with 1.5.32: [antigravity-1.6.1-diff.json](antigravity-1.6.1-diff.json).

The extractor locates the original Go `TypeBuilder.RawDescriptor` slice setup
in the ELF machine code. It verifies the pointer store and equal length/capacity
stores, then parses **exactly that native byte span**. The manifest records each
file's native byte offset, virtual address, exact length, raw SHA-256, serialized
descriptor SHA-256, dependencies, and the pointer/length/capacity instruction
addresses. No native executable is executed during extraction.

The exact-slice method introduced for 1.5.30 replaced the audit's earlier
protobuf-boundary heuristic. Proto2 files can
omit a final `syntax` field; scanning until an apparent protobuf end had read
adjacent string data for six files and failed on a seventh. Exact native slice
lengths resolve all seven, including the 500-byte `retention_annotations.proto`.
Every file in the current closure has an exact native slice observation.

The output is a deterministic `FileDescriptorSet` serialization of those
unmodified native descriptor messages in dependency-first order. It is not a
concatenation of ELF byte spans. Unknown Google descriptor options are retained.

## Explicit roots and scope

The root list is pinned in
[`scripts/schema/cli-1.6.1.json`](../../../scripts/schema/cli-1.6.1.json) and
copied into the provenance manifest. It preserves the existing reflection scope
while refreshing every root and every import to the same native release.

| Root family | Root files |
|---|---|
| Consumer CCPA inference, media and control | `google/internal/cloud/code/v1internal/cloudcode.proto`, `google/internal/cloud/code/v1internal/prediction_service.proto` |
| GCA AICode inference, voice and control | `google/gca/aicode/v1main/management_service.proto`, `prediction_service.proto`, `remote_agent_proxy.proto` in the same directory |
| Business AICode | `google/cloud/businessaicode/v1main/prediction_service.proto`; `google/cloud/businessaicode/v1beta/management_service.proto`, `prediction_service.proto`, `telemetry_service.proto` |
| Existing AI Platform reference types | `google/cloud/aiplatform/v1beta1/agent_service.proto`, `prediction_service.proto`, `task_service.proto` |
| Existing native agent reference types | `third_party/gemini_coder/framework/executor/agentexecutor/proto/inputs.proto`, `third_party/gemini_coder/proto/service.proto` |

Consumer imports include onboarding, model catalog, quota summary, admin
controls, native content/tools/thinking/usage, and long-running operations.
`QuotaAccessOverride` is the original two-field message in both consumer and
GCA AICode schemas: `label` is string field 1 and `description` is string field 2.
Its parents are `UserTier.quota_access_override` field 16 and
`License.quota_access_override` field 4 respectively.

The closure retains the consumer `UploadMedia` and `LookupMedia` RPCs,
their request/response definitions, and all media dependencies. It also contains
the business `BidiGenerateContent`/dictation definitions and the separate
existing GCA bidirectional voice definitions. These RPCs are distinct from
ordinary `GenerateContent`; including descriptors does **not** claim to expose
new gateway routes, implement a voice runtime, or require an upload for every
Responses image/audio input. Existing `inlineData` and `fileData` types remain
available. Runtime support is assessed at the relevant translation/transport
entry point, not inferred from the presence of a descriptor.

This is the full closure of the declared roots, not a claim to collect every
unrelated protobuf in the executable or implement every reflected service.

## Changes from 1.5.32

The closure contains the same 178 files: 159 serialized descriptors are
byte-identical and 19 differ. The CCPA and AICode inference services, CCPA
model catalog and GCA AICode management definitions are unchanged. The AI
Platform content descriptors change options, not the shapes of their fields.

The [structural comparison](antigravity-1.6.1-diff.json) counts nested types:
101 messages and 19 enums were added, 10 messages and 2 enums removed, and
7 existing enums extended. Retained messages gained 96 fields and lost 4.
One field was renamed. All 18 new RPCs belong to remote-agent and language
services; no existing RPC was removed or changed signature. Those definitions
do not add gateway routes.

| Changed file(s) | Schema difference |
|---|---|
| AI Platform `master/content.proto` and `v1beta1/content.proto` | Options changed on the `MAX` enum value (6); its name and number are unchanged. |
| `google/cloud/businessaicode/v1beta/management_service.proto` | `ConfigurableExperience.supported_locations` (field 7). |
| `google/gca/aicode/v1main/remote_agent_proxy.proto` and Jetski `language_server.proto` | Remote sessions, agent pools, local machines and related definitions; 12 and 6 new RPCs respectively. The language service renamed string field 2 of `RotateRemoteControlHostIdentityResponse` from `host_public_key_pem` to `host_public_key` (JSON `hostPublicKey`). |
| Six `learning/genai/api/interactions/proto/` files | Removed `AntigravityAgentConfig.subagents_config`, `Function.behavior`, `VideoStreamAppend.resolution` and `AudioConfig.activity_handling`, plus associated types. `steps.proto` and `sse_events.proto` changed options or annotations. These are separate from `GenerateContent`. |
| `google/api/httpbody.proto` | Only unknown annotation bytes changed. |
| `third_party/gemini_coder/proto/trajectory.proto` | `Trajectory.active_window` (field 11) and its `ActiveWindow` type. |
| Jetski `codeium_common.proto`, `cortex.proto`, `hooks.proto`, `jetbox_state.proto` | Display metadata, execution and policy settings, media generation configuration, hook metadata and user settings. |
| Jetski `remote_agent_proxy.proto` and `voice.proto` | Telemetry and plugin metadata, hybrid setup and agent voice conversations. |

The diff matches fields by number and resolves oneof membership by declaration
name. The embedded descriptors retain known options and unknown annotation bytes;
the per-file digests cover both.

## Reproduce and check

Use Python 3 with the pinned dependencies from
[`scripts/schema/requirements.txt`](../../../scripts/schema/requirements.txt).
Run from the repository root with the SHA-256-verified official binary:

```sh
python3 -m venv /tmp/agp-schema-env
/tmp/agp-schema-env/bin/pip install -r scripts/schema/requirements.txt

/tmp/agp-schema-env/bin/python scripts/schema/extract.py \
  --binary /absolute/path/to/official-1.6.1/antigravity \
  --profile scripts/schema/cli-1.6.1.json \
  --out internal/wire/schema/antigravity-1.6.1-descriptors.pb \
  --provenance internal/wire/schema/antigravity-1.6.1-provenance.json \
  --check

go test ./internal/wire -run 'TestCLI161|TestCLI13[012]|TestDecodeMessage|TestSchemaAndNativeIdentity|TestNativeUserAgent'
```

`--check` regenerates the closure and manifest in memory and requires both files
to match byte for byte; it does not write them. Omit `--check` only when
intentionally regenerating the pinned assets. The extractor rejects another
binary hash, missing/ambiguous native slices, unresolved imports, and dependency
cycles. It never substitutes a descriptor from the installed Python protobuf
package or a previous CLI version.

The Go gates check the pinned bundle hash, every per-file digest and native
slice length, all recursive imports, absence of files outside the declared
closure, successful reflection initialization, real quota override field
numbers/types, and media/voice method input/output/streaming boundaries.
The 1.5.31 regression cases continue to exercise AICode media fields, optional
zero-valued metadata, and conflicting metadata oneof members. The 1.5.32 catalog
regression checks the new repeated field numbers/types and strict round-trip
preservation of model-mode and model-upgrade metadata.

## Reflection compatibility and decode semantics

The original Google compiler accepts internal extensions that public Go
`protodesc` rejects. `schema.go` normalizes only its in-memory reflection copy:
non-options extension declarations are omitted, and legacy MessageSet encoding
and its extension ranges are cleared. MessageSet occurs in internal testing
credentials/annotation types and is not used by this gateway. Its proprietary
extension encoding is not supported. The embedded descriptor file remains
unchanged; native inference, content, tools, usage and control fields are not
patched.

Responses use the native `DiscardUnknown` and canonical ProtoJSON projection.
Known additions are recognized by their actual 1.6.1 descriptors. Unknown
fields are discarded, snake_case aliases are canonicalized, default-valued
fields are omitted according to protobuf rules, and unknown-only empty model
events retain the native skip behavior. Raw JSON is not merged back into the
normalized message. Request encoding remains strict about unknown fields.

## Historical evidence

The 1.5.28, 1.5.30, 1.5.31 and 1.5.32 bundles remain historical references;
the runtime does not embed or load them. The original 1.5.28
SHA-256 is `f8c8b2964c92558da18fe595005c0fa2ddc7de8cda23cf28a75b65e8612e6d67`.
The 1.5.30 bundle SHA-256 is
`c1d82f34a3b3a44d63612025bef7c10d622d56f4d2d4325f464817e9b3d76c3f`, and its
original extraction profile and provenance remain unchanged. The 1.5.31 bundle
SHA-256 is `51a82d323cbe269fb3b54aaacce94af5aaa19d42881d08e4cbbb0a04de6ee5f5`;
its original extraction profile and provenance are also unchanged. The
[1.5.32 bundle](antigravity-1.5.32-provenance.json) SHA-256 is
`58ad8374ff633e96a72731210b5d3ca00f526a03cfd686e423fbd42c36657db8`.
Sanitized wire goldens keep their original version labels. They provide
regression inputs, not independent proof that every 1.6.1 branch behaves
identically.

No original executable, raw authentication data, or complete native system
prompt is redistributed. Descriptor definitions establish message shape and
presence, not Google production acceptance, transport fingerprint equality, or
full agent behavior parity.
