// Optional conformance test for the published Pi provider, including a tool
// result round trip. Arguments: EVENTS_JSON PI_PACKAGE_DIRECTORY REPLAY_JSON.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import http from 'node:http';
import { pathToFileURL } from 'node:url';

const [fixture, piDirectory, replayPath] = process.argv.slice(2);
if (!fixture || !piDirectory || !replayPath) throw new Error('Usage: check-pi-sdk.mjs EVENTS_JSON PI_PACKAGE_DIRECTORY REPLAY_JSON');
const { stream } = await import(pathToFileURL(`${piDirectory}/dist/api/openai-responses.js`).href);
const { normalizeContext } = await import(pathToFileURL(`${piDirectory}/dist/utils/transcript.js`).href);
const events = JSON.parse(await readFile(fixture, 'utf8'));
const requests = [];
const server = http.createServer(async (req, res) => {
  const chunks = []; for await (const chunk of req) chunks.push(chunk);
  requests.push(JSON.parse(Buffer.concat(chunks).toString()));
  res.setHeader('Content-Type', 'text/event-stream');
  for (const event of events) res.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`);
  res.end();
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
try {
  const model = {
    id: 'gemini-native', name: 'Gateway fixture', api: 'openai-responses', provider: 'antigravity-protocol',
    baseUrl: `http://127.0.0.1:${server.address().port}/v1`, reasoning: true, input: ['text', 'image'],
    contextWindow: 1048576, maxTokens: 8192, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
    compat: { supportsLongCacheRetention: false, supportsExplicitPromptCacheMode: false, supportsStrictMode: false,
      supportsAdditionalTools: false, supportsToolSearch: false, supportsOpenAIGrammarTools: false, supportsMidConvoEffort: false },
  };
  const context = {
    systemPrompt: 'Use the supplied tools.\nAGENTS.md: keep project rules and local tool permissions.',
    tools: [{ name: 'read_file', description: 'Read a file', parameters: { type: 'object', properties: { Path: { type: 'string' } }, required: ['Path'] } }],
    messages: [{ role: 'user', content: 'Inspect README.md', timestamp: 123 }],
  };
  const options = { apiKey: 'fixture', reasoningEffort: 'high', reasoningSummary: 'auto', sessionId: 'pi-session', maxRetries: 0 };
  const first = stream(model, normalizeContext(context), options);
  const output = await first.result();
  assert.equal(output.stopReason, 'toolUse', output.errorMessage);
  const thinking = output.content.find(item => item.type === 'thinking');
  assert.ok(JSON.parse(thinking.thinkingSignature).encrypted_content);
  const call = output.content.find(item => item.type === 'toolCall');
  assert.ok(call.id.startsWith('native-sdk-call|fc_'));
  assert.deepEqual(call.arguments, { Path: 'README.md' });
  assert.equal(output.usage.input, 15);
  assert.equal(output.usage.cacheRead, 5);
  assert.equal(output.usage.output, 9);
  context.messages.push(output, { role: 'toolResult', toolCallId: call.id, toolName: call.name, content: [{ type: 'text', text: 'file contents' }], isError: false, timestamp: 124 });
  const next = stream(model, normalizeContext(context), options);
  const second = await next.result();
  assert.equal(second.stopReason, 'toolUse', second.errorMessage);
  const replay = requests[1];
  assert.equal(replay.store, false);
  assert.equal(replay.prompt_cache_key, 'pi-session');
  const replayCall = replay.input.find(item => item.type === 'function_call');
  assert.equal(replayCall.call_id, 'native-sdk-call');
  assert.equal(replay.input.find(item => item.type === 'function_call_output').call_id, 'native-sdk-call');
  assert.ok(replay.input.find(item => item.type === 'reasoning').encrypted_content);
  await writeFile(replayPath, JSON.stringify(replay, null, 2), { mode: 0o600 });
  console.log(JSON.stringify({ ok: true, requests: requests.length, stopReason: output.stopReason, opaqueReasoning: true, nativeCallIDPreserved: true }));
} finally { await new Promise(resolve => server.close(resolve)); }
