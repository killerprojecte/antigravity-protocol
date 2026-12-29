# Pinned native wire descriptors

The runtime embeds `antigravity-1.6.5-descriptors.pb`: the **complete recursive
dependency closure of 14 explicitly listed roots**, containing 179 descriptor
files extracted from the official Linux/amd64 Antigravity CLI **1.6.5**. All
members come from that executable. There are no handwritten message/field
additions, empty placeholder messages, or fallbacks to the previous bundle.

## Provenance

- Official archive: <https://storage.googleapis.com/antigravity-public/antigravity-cli/1.6.5-6320729260687360/linux-x64/cli_linux_x64.tar.gz>
- [Release checksums and compiler](../../../docs/evidence/official-release-1.6.5.json)
- Executable SHA-256: `effda63696d55f797d5035dcbb36337b02d74ac627c1d01ea2919feef2007056`
- Descriptor set SHA-256: `173d2c8ef1bab343a9981afab551f813f8d9a9781bcac1cfc565b297dcace81d`
- Descriptor set size: 2,068,452 bytes.
- Per-file evidence: [antigravity-1.6.5-provenance.json](antigravity-1.6.5-provenance.json).
- Comparison with 1.6.4: [antigravity-1.6.5-diff.json](antigravity-1.6.5-diff.json).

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
[`scripts/schema/cli-1.6.5.json`](../../../scripts/schema/cli-1.6.5.json) and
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

## Changes from 1.6.4

The same 14 roots resolve to 179 files, of which 168 are byte-identical.
The [structural comparison](antigravity-1.6.5-diff.json) shows no changes to
ordinary CCPA or AICode inference request shapes or existing RPC signatures.

CCPA adds `FetchAvailableModelsResponse.video_generation_model_ids` (repeated
string, field 21, JSON `videoGenerationModelIds`). Discovery still uses
`agentModelSorts` for agent eligibility. A video-only entry is not an agent
model; an ID in both lists remains eligible. The separate `GenerateVideo`,
`GetVideoOperation` and `DownloadVideo` RPCs are not gateway endpoints.

The remote agent proxy adds `ListContextProviders`, `ResolveContextUri` and
`SearchContext`. The language service drops `GetWorkingDirectories` and
`UpdatePRForWorktree`. Neither change affects Responses tool calls.

[Isolated tool round trips](../../../docs/evidence/native-kv-blocks-1.6.5.json)
with `supportsKvBlocks` off and on showed the same request keys, generation
settings, label names and role/part shapes on both routes.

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
  --binary /absolute/path/to/official-1.6.5/antigravity \
  --profile scripts/schema/cli-1.6.5.json \
  --out internal/wire/schema/antigravity-1.6.5-descriptors.pb \
  --provenance internal/wire/schema/antigravity-1.6.5-provenance.json \
  --check

go test ./internal/wire -run 'TestCLI16[45]|TestCLI13[012]|TestDecodeMessage|TestSchemaAndNativeIdentity|TestNativeUserAgent'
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
Known additions are recognized by their actual 1.6.5 descriptors. Unknown
fields are discarded, snake_case aliases are canonicalized, default-valued
fields are omitted according to protobuf rules, and unknown-only empty model
events retain the native skip behavior. Raw JSON is not merged back into the
normalized message. Request encoding remains strict about unknown fields.

## Historical evidence

The 1.5.28, 1.5.30, 1.5.31, 1.5.32, 1.6.1, 1.6.2 and 1.6.4 bundles remain historical references;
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
regression inputs, not independent proof that every 1.6.5 branch behaves
identically.

No original executable, raw authentication data, or complete native system
prompt is redistributed. Descriptor definitions establish message shape and
presence, not Google production acceptance, transport fingerprint equality, or
full agent behavior parity.
