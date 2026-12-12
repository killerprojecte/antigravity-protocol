#!/usr/bin/env bash
set -euo pipefail

AGP_GO=${AGP_GO:-go}
AGP_NODE=${AGP_NODE:-node}
AGP_TEST_WORK=$(mktemp -d)
trap 'rm -rf "$AGP_TEST_WORK"' EXIT
AGP_TEST_PACKAGES=${AGP_SDK_DIR:-"$AGP_TEST_WORK/packages"}

if [ ! -f "$AGP_TEST_PACKAGES/node_modules/openai/index.mjs" ] || [ ! -f "$AGP_TEST_PACKAGES/node_modules/@earendil-works/pi-ai/dist/api/openai-responses.js" ] || [ ! -f "$AGP_TEST_PACKAGES/node_modules/@opencode/ai/dist/providers/openai.js" ]; then
  npm install --no-audit --no-fund --no-save --no-package-lock --prefix "$AGP_TEST_PACKAGES" \
    openai@7.72.0 @earendil-works/pi-ai@1.9.1 @opencode/ai@2.5.1
fi

for AGP_TEST_SCENARIO in basic interleaved unsigned-interleaved; do
  AGP_TEST_FIXTURES="$AGP_TEST_WORK/$AGP_TEST_SCENARIO"
  mkdir -p "$AGP_TEST_FIXTURES"
  printf 'Checking Responses SDK scenario: %s\n' "$AGP_TEST_SCENARIO"
  AGY_RESPONSES_SDK_SCENARIO="$AGP_TEST_SCENARIO" \
  AGY_RESPONSES_SDK_FIXTURE="$AGP_TEST_FIXTURES/events.json" \
    "$AGP_GO" test ./internal/responses -run TestSDKFixtureExport -count=1

  "$AGP_NODE" internal/responses/testdata/check-openai-sdk.mjs \
    "$AGP_TEST_FIXTURES/events.json" "$AGP_TEST_PACKAGES/node_modules/openai/index.mjs" "$AGP_TEST_FIXTURES/openai-replay.json"
  "$AGP_NODE" internal/responses/testdata/check-pi-sdk.mjs \
    "$AGP_TEST_FIXTURES/events.json" "$AGP_TEST_PACKAGES/node_modules/@earendil-works/pi-ai" "$AGP_TEST_FIXTURES/pi-replay.json"
  "$AGP_NODE" internal/responses/testdata/check-opencode-sdk.mjs \
    "$AGP_TEST_FIXTURES/events.json" "$AGP_TEST_PACKAGES/node_modules/@opencode/ai" "$AGP_TEST_FIXTURES/opencode-replay.json"

  AGY_RESPONSES_SDK_SCENARIO="$AGP_TEST_SCENARIO" \
  AGY_OPENAI_REPLAY_FIXTURE="$AGP_TEST_FIXTURES/openai-replay.json" \
  AGY_PI_REPLAY_FIXTURE="$AGP_TEST_FIXTURES/pi-replay.json" \
  AGY_OPENCODE_REPLAY_FIXTURE="$AGP_TEST_FIXTURES/opencode-replay.json" \
    "$AGP_GO" test ./internal/responses -run 'Test(Pi|OpenCode|OpenAI)SDKReplayImport' -count=1 -v
done

AGP_CLIENT_CONFIG_FIXTURE="$AGP_TEST_WORK/client-config.json" \
  "$AGP_GO" test ./internal/clientconfig -run TestCatalogControlsInClientConfiguration -count=1
"$AGP_NODE" internal/clientconfig/check-sdk-config.mjs \
  "$AGP_TEST_WORK/client-config.json" "$AGP_TEST_WORK/basic/events.json" "$AGP_TEST_PACKAGES/node_modules"
