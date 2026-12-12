// Run with an installed official SDK, outside the Go module dependency tree:
//   npm install --prefix /tmp/agy-sdk-check openai
//   AGY_RESPONSES_SDK_FIXTURE=/tmp/agy-events.json go test ./internal/responses -run TestSDKFixtureExport
//   node internal/responses/testdata/check-openai-sdk.mjs /tmp/agy-events.json /tmp/agy-sdk-check/node_modules/openai/index.mjs /tmp/agy-openai-replay.json
import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';
import http from 'node:http';
import { pathToFileURL } from 'node:url';

const [fixture, sdkPath, replayPath] = process.argv.slice(2);
if (!fixture || !sdkPath) throw new Error('Usage: check-openai-sdk.mjs EVENTS_JSON OPENAI_INDEX_MJS [REPLAY_JSON]');
const { default: OpenAI } = await import(pathToFileURL(sdkPath).href);
const events = JSON.parse(await readFile(fixture, 'utf8'));
const final = events.at(-1).response;
const requests = [];
const server = http.createServer(async (req, res) => {
  const chunks = []; for await (const chunk of req) chunks.push(chunk);
  const body = JSON.parse(Buffer.concat(chunks).toString());
  requests.push(body);
  if (!body.stream) { res.setHeader('Content-Type', 'application/json'); res.end(JSON.stringify(final)); return; }
  res.setHeader('Content-Type', 'text/event-stream');
  for (const event of events) res.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`);
  res.end();
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
try {
  const client = new OpenAI({ apiKey: 'fixture', baseURL: `http://127.0.0.1:${server.address().port}/v1`, maxRetries: 0 });
  const instructions = 'Use the supplied tools.\nAGENTS.md: keep project rules and local tool permissions.';
  const input = [
    { role: 'system', content: 'Workspace: /fixture/project.' },
    { role: 'developer', content: 'Keep approval decisions in the client.' },
    { role: 'user', content: 'Inspect README.md' },
  ];
  const tools = [{ type: 'function', name: 'read_file', description: 'Read a file', parameters: { type: 'object', properties: { Path: { type: 'string' } }, required: ['Path'] }, strict: false }];
  const stream = client.responses.stream({ model: 'gemini-native', instructions, input, tools, store: false, include: ['reasoning.encrypted_content'] });
  let count = 0; for await (const event of stream) { assert.equal(event.sequence_number, count); count++; }
  const response = await stream.finalResponse();
  assert.equal(response.id, 'resp_sdk_fixture');
  assert.equal(response.status, 'completed');
  assert.equal(response.output_text, 'I will inspect it.');
  assert.equal(response.output.length, final.output.length);
  const reasoning = response.output.find(item => item.type === 'reasoning');
  assert.deepEqual(reasoning.summary, final.output.find(item => item.type === 'reasoning').summary);
  assert.ok(reasoning.encrypted_content);
  const call = response.output.find(item => item.type === 'function_call');
  assert.equal(call.call_id, 'native-sdk-call');
  assert.deepEqual(JSON.parse(call.arguments), { Path: 'README.md' });
  assert.equal(response.usage.total_tokens, 29);
  assert.equal(response.usage.input_tokens_details.cached_tokens, 5);
  assert.equal(response.usage.output_tokens_details.reasoning_tokens, final.usage.output_tokens_details.reasoning_tokens);
  const unary = await client.responses.create({ model: 'gemini-native', input: 'inspect README' });
  assert.equal(unary.id, response.id);
  const second = await client.responses.create({ model: 'gemini-native', instructions, tools, store: false, include: ['reasoning.encrypted_content'], input: [
    ...input, ...response.output,
    { type: 'function_call_output', call_id: call.call_id, output: 'file contents' },
  ] });
  assert.equal(second.status, 'completed');
  const replay = requests.at(-1);
  assert.equal(replay.instructions, instructions);
  assert.equal(replay.input.find(item => item.role === 'system').content, input[0].content);
  assert.equal(replay.input.find(item => item.role === 'developer').content, input[1].content);
  assert.ok(replay.input.find(item => item.type === 'reasoning').encrypted_content);
  assert.equal(replay.input.find(item => item.type === 'function_call').call_id, 'native-sdk-call');
  assert.equal(replay.input.find(item => item.type === 'function_call_output').call_id, 'native-sdk-call');
  if (replayPath) await writeFile(replayPath, JSON.stringify(replay, null, 2), { mode: 0o600 });
  console.log(JSON.stringify({ ok: true, eventCount: count, outputItems: response.output.length, streamedAndUnary: true, opaqueReasoning: true, nativeCallIDPreserved: true }));
} finally { await new Promise(resolve => server.close(resolve)); }
