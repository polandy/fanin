'use strict';
// SCENARIOS UI-R29: the live view's pure parts, no browser: the event-stream parser over a fetch body and the line
// tint of the terminal.
const test = require('node:test');
const assert = require('node:assert');

const load = () => import('../../internal/api/web/livetext.js');

test('UI-R29 sseFrames splits a stream into frames and keeps the partial rest', async () => {
  const { sseFrames } = await load();
  const a = sseFrames(': open\n\nevent: screen\ndata: {"text":"a"}\n\nevent: ended\nda');
  assert.deepStrictEqual(a.frames, [{ event: 'screen', data: '{"text":"a"}' }]);
  assert.strictEqual(a.rest, 'event: ended\nda');
  const b = sseFrames(a.rest + 'ta: {}\r\n\r\nevent: heartbeat\ndata:\n\n');
  assert.deepStrictEqual(b.frames, [{ event: 'ended', data: '{}' }, { event: 'heartbeat', data: '' }]);
  assert.strictEqual(b.rest, '');
  const c = sseFrames('data: one\ndata: two\n\n');
  assert.deepStrictEqual(c.frames, [{ event: 'message', data: 'one\ntwo' }], 'data lines join, the default event is message');
});

test('UI-R29 lineKind tints tool calls, diff lines and thinking, nothing else', async () => {
  const { lineKind } = await load();
  const cases = [
    ['⏺ Bash(go test ./...)', 'tool'],
    ['● Read(file.go)', 'tool'],
    ['      12 +  added line', 'add'],
    ['+new line', 'add'],
    ['      13 -  removed line', 'del'],
    ['-old line', 'del'],
    ['✻ Thinking…', 'think'],
    ['∴ Thinking about the store', 'think'],
    ['- a list item', ''],
    ['--- a/file.go', ''],
    ['+++ b/file.go', ''],
    ['plain output', ''],
    ['', ''],
  ];
  for (const [line, want] of cases) assert.strictEqual(lineKind(line), want, JSON.stringify(line));
});

test('UI-R29 liveElapsed reads as seconds, minutes or hours', async () => {
  const { liveElapsed } = await load();
  assert.strictEqual(liveElapsed(42 * 1000), '42 s');
  assert.strictEqual(liveElapsed(38 * 60000 + 5000), '38 min');
  assert.strictEqual(liveElapsed(125 * 60000), '2 h 5 min');
  assert.strictEqual(liveElapsed(-5), '0 s');
});
