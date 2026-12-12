// Optional conformance test for the published OpenCode AI provider, including
// its opaque native metadata replay. Arguments: EVENTS_JSON PACKAGE_DIR REPLAY_JSON.
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import http from 'node:http';
import { pathToFileURL } from 'node:url';

const [fixture, packageDirectory, replayPath] = process.argv.slice(2);
if (!fixture || !packageDirectory || !replayPath) throw new Error('Usage: check-opencode-sdk.mjs EVENTS_JSON PACKAGE_DIR REPLAY_JSON');
const { AI, tool, Message } = await import(pathToFileURL(`${packageDirectory}/dist/index.js`).href);
const { model } = await import(pathToFileURL(`${packageDirectory}/dist/providers/openai.js`).href);
const events = JSON.parse(await readFile(fixture, 'utf8'));
const expectedReasoning = events.at(-1).response.output.find(item => item.type === 'reasoning').summary.map(part => part.text).join('');
const requests = [];
const server = http.createServer(async (req, res) => {
  const chunks = []; for await (const chunk of req) chunks.push(chunk);
  requests.push(JSON.parse(Buffer.concat(chunks).toString()));
  res.setHeader('Content-Type', 'text/event-stream');
  for (const event of events) res.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`);
  res.end();
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
const client = AI.make();
try {
  const selected = model('gemini-native', { baseURL: `http://127.0.0.1:${server.address().port}/v1`, apiKey: 'fixture' });
  const system = 'Use the supplied tools.\nAGENTS.md: keep project rules and local tool permissions.';
  const tools = [tool({ name: 'read_file', description: 'Read a file', input: { type: 'object', properties: { Path: { type: 'string' } }, required: ['Path'] } })];
  const first = await client.generate({ model: selected, system, prompt: 'Inspect README.md', tools });
  assert.equal(first.finish.reason, 'tool-calls');
  assert.equal(Message.text(first.message), 'I will inspect it.');
  assert.equal(Message.reasoning(first.message), expectedReasoning);
  const call = Message.toolCalls(first.message)[0];
  assert.equal(call.id, 'native-sdk-call');
  assert.deepEqual(call.input, { Path: 'README.md' });
  assert.equal(first.usage.nonCachedInputTokens, 15);
  assert.equal(first.usage.cacheReadInputTokens, 5);
  assert.equal(first.usage.totalTokens, 29);
  const second = await client.generate({ model: selected, system, tools, messages: [
    Message.user('Inspect README.md'), first.message,
    Message.tool({ id: call.id, name: call.name, result: { type: 'text', value: 'file contents' } }),
  ] });
  assert.equal(second.finish.reason, 'tool-calls');
  const replay = requests[1];
  assert.equal(replay.store, false);
  assert.ok(replay.input.find(item => item.type === 'reasoning').encrypted_content);
  assert.equal(replay.input.find(item => item.type === 'function_call').call_id, 'native-sdk-call');
  assert.equal(replay.input.find(item => item.type === 'function_call_output').call_id, 'native-sdk-call');
  await writeFile(replayPath, JSON.stringify(replay, null, 2), { mode: 0o600 });
  console.log(JSON.stringify({ ok: true, requests: requests.length, finish: first.finish.reason, opaqueReasoning: true, nativeCallIDPreserved: true }));
} finally { await client.dispose(); await new Promise(resolve => server.close(resolve)); }
