# Original signature replay captures

`original-signature-replay.json` contains 16 observations of the original
Antigravity CLI 1.5.28 Linux x64 executable: ten CCPA runs and six AICode runs.
The executable's SHA-256 is
`ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16`.

Each original-client run used a loopback-only network namespace, synthetic
account/token fixtures, a local TLS server and a sandbox containing a single
fixture file. The server returned controlled thought, visible text, signature
and `read_file` call parts. The original client executed that read-only tool,
then sent a second inference request. Every retained run exited successfully.
No Google production request was made.

Each fixture records:

- The exact controlled response parts, grouped by their actual SSE block.
- The original client's next-request model content, extracted without rewriting
  parts or signatures.
- SHA-256 hashes of the executable, full local capture, first response body and
  second inference request body, for provenance.

The fixture projection contains no embedded system prompt or account token.
The original full captures and the modified isolated capture harness were kept
as analysis intermediates under `agy-analysis/work/v2/response-parity`.

The matrix distinguishes behaviors that request-builder tests alone cannot
prove: text signatures become message-level bytes, fragments concatenate after
base64 decoding, standalone tails survive across SSE blocks, call-specific
signatures are not overwritten, and interleaved thought/text/calls are assembled
into the original native replay order. `TestOriginalSignatureReplayMatrix`
also roundtrips every case through the encrypted Responses reasoning capsule.

```sh
go test ./internal/responses -run 'TestOriginal(SignatureReplayMatrix|SignedThoughtToolReplay)' -count=1
```

These fixtures establish the covered client transformations. They do not
establish server acceptance, production account eligibility, complete agent
orchestration equivalence, or server-side indistinguishability.
