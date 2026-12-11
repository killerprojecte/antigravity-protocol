# Pinned wire descriptors

`antigravity-1.5.28-descriptors.pb` is an unmodified, dependency-complete
FileDescriptorSet (178 files) extracted from the publicly released Linux x64
Antigravity CLI 1.5.28 binary.

- Release archive: <https://github.com/google-antigravity/antigravity-cli/releases/download/1.5.28/agy_cli_linux_x64.tar.gz>
- Executable SHA-256: `ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16`
- Descriptor set SHA-256: `f8c8b2964c92558da18fe595005c0fa2ddc7de8cda23cf28a75b65e8612e6d67`

No original executable or embedded agent prompts are distributed. Descriptors
define message names, field numbers, enums and presence, rather than behavior.

The original Google compiler accepts internal extensions that public Go
`protodesc` rejects. `schema.go` normalizes only its in-memory reflection copy:
non-options extension declarations are omitted, and legacy MessageSet encoding
and its extension ranges are cleared. MessageSet occurs in internal testing
credentials/annotation types and is not used by this gateway. Its proprietary
extension encoding is not supported. Native inference, tools, content, usage,
control-plane, license and OAuth messages are unaffected. The embedded file
remains byte-for-byte unchanged.

`../testdata/original-wire-goldens.json` contains five sanitized requests captured
by executing that original binary against isolated local TLS mock services. Text
prompts and tool descriptions are replaced with byte-length/hash markers. These
tests compare request structure and optional presence; they do not establish
Google production acceptance, TLS fingerprint equality, or model output parity.
