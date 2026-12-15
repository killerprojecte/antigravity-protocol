# Pinned native wire descriptors

The runtime embeds `antigravity-1.5.31-descriptors.pb`: the **complete recursive
dependency closure of 14 explicitly listed roots**, containing 178 descriptor
files extracted from the official Linux/amd64 Antigravity CLI **1.5.31**. All
members come from that executable. There are no handwritten message/field
additions, empty placeholder messages, or fallbacks to the previous bundle.

## Provenance

- Official archive: <https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.31-6688508300099584/linux-x64/cli_linux_x64.tar.gz>
- Archive SHA-512: `b9ac5518d117a83a2e785a9d8e82f923a3b90fc2babf412fce90d374d82627a1b40e3b54896420e70b2cb2ecbdd92ba83f14b1400ca543d377da1ade3437bb9b`
- Executable SHA-256: `e7d3e36a732ab4feca4021f6443ed154999314ae6674a250c7fee2c8acb05aec`
- Descriptor set SHA-256: `51a82d323cbe269fb3b54aaacce94af5aaa19d42881d08e4cbbb0a04de6ee5f5`
- Descriptor set size: 1,984,427 bytes.
- Per-file evidence: [antigravity-1.5.31-provenance.json](antigravity-1.5.31-provenance.json).
- Comparison with 1.5.30: [antigravity-1.5.31-diff.json](antigravity-1.5.31-diff.json).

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
[`scripts/schema/cli-1.5.31.json`](../../../scripts/schema/cli-1.5.31.json) and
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

## Changes from 1.5.30

The same 178 files remain in the closure: 163 serialized descriptors are
identical and 15 differ. The structural comparison records 54 added messages,
2 removed internal messages, 62 added fields and 4 removed fields on retained
messages, 9 added enums, and 14 added RPCs. Message and enum counts include nested
definitions. Existing field shapes and RPC signatures do not change; oneof
membership is compared by declaration name rather than its position in the
descriptor. Unknown annotation bytes are also included in each file hash.

| Changed file(s) | Schema difference |
|---|---|
| `google/gca/aicode/v1main/prediction_service.proto` | `Part` gains media resolution, processing and document/spreadsheet/audio metadata; `FunctionResponsePart` gains `fileData` and the corresponding metadata; blobs and file data gain display names; video metadata gains content layers. |
| `google/internal/cloud/code/v1internal/onboarding.proto`; `google/cloud/businessaicode/v1beta/management_service.proto` | `AdminControls.FeatureControls.live_voice_enabled`, boolean field 6. |
| `google/cloud/aiplatform/master/prediction_service.proto`; `google/cloud/aiplatform/v1beta1/prediction_service.proto` | `ChatCompletionsRequest.ExtraBody.cache_control` field 12 and `ExtraPart.cache_control` field 5. These are not new `GenerateContent` controls. |
| `google/cloud/aiplatform/v1beta1/task_events.proto`; `task_router_channel_type.proto` in the same directory | Live-session task events and the Google Slides comments channel enum. |
| `google/cloud/aiplatform/v1beta1/task.proto` | Only unknown annotation bytes change; the descriptor is identical after unknown fields are removed from comparison copies. The embedded bytes retain those annotations. |
| `google/gca/aicode/v1main/remote_agent_proxy.proto` | Remote-agent wait/recovery, feature flags and file/directory management definitions; 6 additional RPCs. |
| `third_party/jetski/language_server_pb/language_server.proto` | Local-agent migration, file/directory, topic-search, UI event and session metadata definitions; 8 additional RPCs. |
| `google/internal/cloud/code/v1internal/jetski_service.proto`; `third_party/jetski/codeium_common_pb/codeium_common.proto` | Data-collection disable-reason fields in `UserSettings` and `UserStatus`. |
| `third_party/jetski/cortex_pb/cortex.proto` | Optional conversation-log prompt override and source auto-resume policy fields. |
| `third_party/jetski/jetbox_state_pb/jetbox_state.proto` | Last-selected custom model label. |
| `third_party/gemini_coder/cider/proto/trajectory_steps.proto` | Internal `TestLog`/`ToolStatus` messages and four `tool_status` fields are removed. These are not part of the gateway's inference request or response messages. |

The CCPA inference and model-catalog descriptors, and the AICode management
descriptor, are byte-identical to 1.5.30. The catalog's existing
`groupedModels[family].defaultThinkingSuffix` is therefore a behavior change to
consume, not a field that should be invented or patched into this release.

The AICode metadata additions are real fields in the new schema. In particular,
`Part.mediaResolution` now has the same level names and numbers as the existing
AI Platform part type. The adapter can retain the existing Responses image
detail mapping instead of deleting it for AICode. Descriptor availability alone
does not introduce a new Responses media-output, voice, remote-agent or file
management API. The new voice policy field is retained during decoding; it does
not establish that an account or model supports live voice.

## Reproduce and check

Use Python 3 with the pinned dependencies from
[`scripts/schema/requirements.txt`](../../../scripts/schema/requirements.txt).
Run from the repository root with the SHA-256-verified official binary:

```sh
python3 -m venv /tmp/agp-schema-env
/tmp/agp-schema-env/bin/pip install -r scripts/schema/requirements.txt

/tmp/agp-schema-env/bin/python scripts/schema/extract.py \
  --binary /absolute/path/to/official-1.5.31/antigravity \
  --profile scripts/schema/cli-1.5.31.json \
  --out internal/wire/schema/antigravity-1.5.31-descriptors.pb \
  --provenance internal/wire/schema/antigravity-1.5.31-provenance.json \
  --check

go test ./internal/wire -run 'TestCLI13[01]|TestDecodeMessage|TestSchemaAndNativeIdentity'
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
The 1.5.31 regression cases additionally exercise strict encoding and decoding
of the new AICode media fields, optional zero-valued metadata, and conflicting
metadata oneof members.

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
Known additions are recognized by their actual 1.5.31 descriptors. Unknown
fields are discarded, snake_case aliases are canonicalized, default-valued
fields are omitted according to protobuf rules, and unknown-only empty model
events retain the native skip behavior. Raw JSON is not merged back into the
normalized message. Request encoding remains strict about unknown fields.

## Historical evidence

The 1.5.28 and 1.5.30 descriptor bundles remain historical references; the runtime
does not embed or load them. The original 1.5.28
SHA-256 is `f8c8b2964c92558da18fe595005c0fa2ddc7de8cda23cf28a75b65e8612e6d67`.
The 1.5.30 bundle SHA-256 is
`c1d82f34a3b3a44d63612025bef7c10d622d56f4d2d4325f464817e9b3d76c3f`, and its
original extraction profile and provenance remain unchanged. Corresponding
sanitized wire goldens keep their original version labels. They provide
regression inputs, not independent proof that every 1.5.31 branch behaves
identically.

No original executable, raw authentication data, or complete native system
prompt is redistributed. Descriptor definitions establish message shape and
presence, not Google production acceptance, transport fingerprint equality, or
full agent behavior parity.
