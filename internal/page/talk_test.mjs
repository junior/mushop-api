// What agents of many kinds send, what a person sees of it, and what goes back
// with the next question. Run it with: node --test internal/page/talk_test.mjs
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { Answer } from './talk.js';

// Events of AG-UI.
const text = (messageId, ...deltas) => [{ type: 'TEXT_MESSAGE_START', messageId, role: 'assistant' }, ...deltas.map((delta) => ({ type: 'TEXT_MESSAGE_CONTENT', messageId, delta })), { type: 'TEXT_MESSAGE_END', messageId }];
const chunk = (messageId, delta, subagentRunId) => ({ type: 'TEXT_MESSAGE_CHUNK', messageId, delta, subagentRunId });
const call = (toolCallId, delta, parentMessageId) => [{ type: 'TOOL_CALL_START', toolCallId, toolCallName: 'search', parentMessageId }, { type: 'TOOL_CALL_ARGS', toolCallId, delta }, { type: 'TOOL_CALL_END', toolCallId }];
const result = (messageId, toolCallId, content) => ({ type: 'TOOL_CALL_RESULT', messageId, toolCallId, content });
const snapshot = (...messages) => ({ type: 'MESSAGES_SNAPSHOT', messages });
const ends = ['TEXT_MESSAGE_END', 'TOOL_CALL_END', 'REASONING_START', 'STEP_FINISHED', 'STATE_DELTA', 'CUSTOM', 'SUBAGENT_FINISHED', ''];

// Messages of a talk. The question of each test is q2, after an earlier one.
const asks = (id, content, name) => ({ id, role: 'user', content, ...name && { name } });
const says = (id, content, ...calls) => ({ id, role: 'assistant', content, ...calls.length && { toolCalls: calls.map(([id, input]) => ({ id, type: 'function', function: { name: 'search', arguments: input } })) } });
const finds = (id, toolCallId, content) => ({ id, role: 'tool', toolCallId, content });
const other = (role, id, content) => ({ id, role, content });
const old = [asks('q1', 'one'), says('a1', 'First.')];
const question = asks('q2', 'two');

const see = (part) => part.text ?? `${part.tool} ${part.input}: ${part.output}`;
const words = (content) => [content].flat().map((part) => typeof part === 'string' ? part : part?.text).join('');
const back = (one) => `${one.role} ${one.id}: ${words(one.content)}${(one.toolCalls ?? []).map((call) => ` [${call.id} ${call.function.arguments}]`).join('')}`;

// Each test has the events, what a person sees, and what goes back behind the
// question, or the whole talk if that is another one than here.
const tests = {
  'a text in pieces': [text('a', 'Here ', 'it is.'), ['Here it is.'], ['assistant a: Here it is.']],
  'a text that is opened again': [[...text('a', 'Here '), ...text('a', 'it is.')], ['Here it is.'], ['assistant a: Here it is.']],
  'two texts at once': [text('a', 'One ', 'two.').flatMap((event, i) => [event, text('b', 'Three ', 'four.')[i]]), ['One two.', 'Three four.'], ['assistant a: One two.', 'assistant b: Three four.']],
  'chunks without ids': [
    [chunk('a', 'I '), { type: 'RAW' }, chunk(undefined, 'look.'), { type: 'TOOL_CALL_CHUNK', toolCallId: 'c', toolCallName: 'search', parentMessageId: 'a', delta: '{' }, { type: 'ACTIVITY_SNAPSHOT' }, { type: 'REASONING_ENCRYPTED_VALUE' }, { type: 'TOOL_CALL_CHUNK', delta: '}' }, result('r', 'c', 'a brush')],
    ['I look.', 'search {}: a brush'], ['assistant a: I look. [c {}]', 'tool r: a brush']],
  'chunks of another agent, behind a text': [[...text('a', 'I ask.'), chunk('b', 'Three ', 'x'), chunk(undefined, 'four.')], ['I ask.', 'Three four.'], ['assistant a: I ask.', 'assistant b: Three four.']],
  'chunks of another agent, behind chunks': [[chunk('a', 'I ask.'), { type: 'REASONING_MESSAGE_CHUNK', messageId: 'h' }, chunk('b', 'Three ', 'x'), chunk(undefined, 'four.')], ['I ask.', 'Three four.'], ['assistant a: I ask.', 'assistant b: Three four.']],
  'chunks of another agent, behind those of a call': [
    [{ type: 'TOOL_CALL_CHUNK', toolCallId: 'c', toolCallName: 'search', delta: '1' }, chunk('b', 'Three ', 'x'), chunk(undefined, 'four.'), result('r', 'c', 'a brush')],
    ['search 1: a brush', 'Three four.'], ['assistant c:  [c 1]', 'tool r: a brush', 'assistant b: Three four.']],
  'chunks around a thought of another agent and an event of a later protocol': [
    [chunk('a', 'One '), { type: 'REASONING_MESSAGE_CHUNK', messageId: 'h', subagentRunId: 'x' }, { type: 'REASONING_MESSAGE_CHUNK' }, chunk(undefined, 'two '), { type: 'LATER' }, chunk(undefined, 'three.')],
    ['One two three.'], ['assistant a: One two three.']],
  'chunks of two agents in turns': [
    [chunk('a', 'One '), chunk('b', 'Three ', 'x'), chunk(undefined, 'two'), chunk(undefined, 'fo', 'x'), chunk('b', 'ur.'), { type: 'STEP_FINISHED', subagentRunId: 'x' }, chunk(undefined, '.')],
    ['One two.', 'Three four.'], ['assistant a: One two.', 'assistant b: Three four.']],
  'chunks that another event of the same agent ends': [
    ends.flatMap((type, i) => [chunk(`${i}`, 'One ', `agent ${i}`), chunk(undefined, 'two.'), { type, subagentRunId: `agent ${i}` }]),
    ends.map(() => 'One two.'), ends.map((_, i) => `assistant ${i}: One two.`)],
  'chunks of a text and a call with the same id': [
    [chunk('1', 'I look.'), { type: 'TOOL_CALL_CHUNK', toolCallId: '1', toolCallName: 'search', parentMessageId: '1', delta: '{' }, { type: 'TOOL_CALL_CHUNK', delta: '}' }, result('r', '1', 'a brush')],
    ['I look.', 'search {}: a brush'], ['assistant 1: I look. [1 {}]', 'tool r: a brush']],
  'chunks of another agent, behind a snapshot': [[chunk('a', 'One.', 'x'), snapshot(...old, question, says('a', 'One.')), chunk('b', 'Three ', 'y'), chunk(undefined, 'four.')], ['One.', 'Three four.'], ['assistant a: One.', 'assistant b: Three four.']],
  'a text that is not from the agent': [[{ type: 'TEXT_MESSAGE_START', messageId: 's', role: 'system' }, { type: 'TEXT_MESSAGE_CONTENT', messageId: 's', delta: 'Be nice.' }, ...text('a', 'Yes.')], ['Yes.'], ['assistant a: Yes.']],
  'an id that an earlier answer has': [[...text('a1', 'Here ').slice(0, 2), snapshot(...old, question), ...text('a1', 'it is.').slice(1)], ['Here it is.'], ['assistant a1: Here it is.']],
  'two calls whose results come in another order': [
    [...text('a', 'I look.'), ...call('c', '1', 'a'), ...call('d', '2', 'a'), result('s', 'd', 'a bowl'), result('r', 'c', 'a brush'), ...text('b', 'Here.')],
    ['I look.', 'search 1: a brush', 'search 2: a bowl', 'Here.'], ['assistant a: I look. [c 1] [d 2]', 'tool r: a brush', 'tool s: a bowl', 'assistant b: Here.']],
  'a result with the id of the message': [[...call('c', '1', 'a'), result('a', 'c', 'a brush'), ...call('d', '2', 'a'), result('s', 'd', 'a bowl')], ['search 1: a brush', 'search 2: a bowl'], ['assistant a:  [c 1] [d 2]', 'tool a: a brush', 'tool s: a bowl']],
  'two calls without a message': [[...call('c', '1'), ...call('d', '2'), result('r', 'c', 'a brush'), result('s', 'd', 'a bowl')], ['search 1: a brush', 'search 2: a bowl'], ['assistant c:  [c 1]', 'tool r: a brush', 'assistant d:  [d 2]', 'tool s: a bowl']],
  'calls that all have the same id': [[...call('c', '1'), result('r', 'c', 'a brush'), ...call('c', '2'), result('s', 'c', 'a bowl')], ['search 1: a brush', 'search 2: a bowl'], ['assistant c:  [c 1]', 'tool r: a brush', 'assistant c:  [c 2]', 'tool s: a bowl']],
  'a call without a result': [[...text('a', 'I ask you.'), ...call('c', '1', 'a'), ...call('d', '2', 'a'), result('r', 'd', 'a bowl')], ['I ask you.', 'search 1: ', 'search 2: a bowl'], ['assistant a: I ask you. [d 2]', 'tool r: a bowl']],
  'a result without a call': [[result('r', 'c', 'a brush'), ...text('a', 'Here.')], ['Here.'], ['assistant a: Here.']],
  'arguments without a call': [[{ type: 'TOOL_CALL_ARGS', toolCallId: 'c', delta: '1' }, result('r', 'c', 'a brush'), ...text('a', 'Here.')], ['Here.'], ['assistant a: Here.']],
  'a text that is only in the snapshot': [[snapshot(...old, question, says('a', 'Here.'))], ['Here.'], ['assistant a: Here.']],
  'a snapshot with other ids': [[...text('a', 'Here.'), snapshot(...old, question, says('b', 'Here.'))], ['Here.'], ['assistant b: Here.']],
  'a snapshot that also has what was not streamed': [[...text('b', 'Here.'), snapshot(...old, question, says('a', 'I look.', ['c', '1']), finds('r', 'c', 'a brush'), says('b', 'Here.'))], ['I look.', 'search 1: a brush', 'Here.'], ['assistant a: I look. [c 1]', 'tool r: a brush', 'assistant b: Here.']],
  'a call without a name': [[snapshot(...old, question, { ...says('a', 'Here.'), toolCalls: [{ id: 'c', type: 'function', function: { name: '', arguments: '1' } }] }, finds('r', 'c', 'a brush'))], ['Here.'], ['assistant a: Here. [c 1]', 'tool r: a brush']],
  'a snapshot in the middle of a text': [[...text('a', 'Here ').slice(0, 2), snapshot(...old, question, says('a', 'Here ')), ...text('a', 'it is.').slice(1)], ['Here it is.'], ['assistant a: Here it is.']],
  'a snapshot in the middle of a call that is not in it': [[call('c', '1', 'm')[0], snapshot(...old, question), ...call('c', '1').slice(1), result('r', 'c', 'a brush'), ...text('a', 'Here.')], ['search 1: a brush', 'Here.'], ['assistant m:  [c 1]', 'tool r: a brush', 'assistant a: Here.']],
  'snapshots in the middle of two texts, with what is complete': [
    [...text('a', 'One ').slice(0, 2), snapshot(...old, question), ...text('b', 'Three ').slice(0, 2), snapshot(...old, question), ...text('a', 'two.').slice(1), snapshot(...old, question, says('a', 'One two.')), ...text('b', 'four.').slice(1)],
    ['One two.', 'Three four.'], ['assistant a: One two.', 'assistant b: Three four.']],
  'a snapshot of the talk before the question': [[snapshot(asks('s', 'They have a cat.'), ...old), ...text('a', 'Here.')], ['Here.'], 'user s: They have a cat.', 'user q1: one', 'assistant a1: First.', 'user q2: two', 'assistant a: Here.'],
  'an empty snapshot': [[snapshot(), ...text('a', 'Here.')], ['Here.'], 'user q2: two', 'assistant a: Here.'],
  'a snapshot without any question': [[snapshot(says('a', 'Here.'))], ['Here.'], 'user q2: two', 'assistant a: Here.'],
  'ids of its own': [[snapshot(asks('x1', 'one'), says('x2', 'First.')), ...text('a', 'Here.'), snapshot(asks('x1', 'one'), says('x2', 'First.'), asks('x3', 'two'), says('x4', 'Here.'))], ['Here.'], 'user x1: one', 'assistant x2: First.', 'user x3: two', 'assistant x4: Here.'],
  'a question in other words': [[snapshot(...old, asks('x', 'Answer this: two'), asks('y', 'A brush.', 'worker'), says('a', 'Here.'))], ['A brush.', 'Here.'], 'user q1: one', 'assistant a1: First.', 'user x: Answer this: two', 'user y: A brush.', 'assistant a: Here.'],
  'a worker with the id of an earlier answer': [[snapshot(...old, asks('x', 'Answer this: two'), asks('a1', 'A brush.', 'worker'))], ['A brush.'], 'user q1: one', 'assistant a1: First.', 'user x: Answer this: two', 'user a1: A brush.'],
  'a question that gets a name': [[snapshot(...old, asks('q2', 'two', 'visitor'), says('a', 'Here.'))], ['Here.'], ['assistant a: Here.']],
  'an old question that gets a name': [[snapshot(asks('q1', 'one', 'visitor'), old[1]), ...text('a', 'Here.')], ['Here.'], ['assistant a: Here.']],
  'words that the agent puts into the talk': [
    [snapshot(...old, asks('q2', 'Answer this: two'), says('a', 'Here.'), asks('x', 'Now ask whether they want more.'), says('b', 'One more?'))],
    ['Here.', 'One more?'], 'user q1: one', 'assistant a1: First.', 'user q2: Answer this: two', 'assistant a: Here.', 'user x: Now ask whether they want more.', 'assistant b: One more?'],
  'a worker that answers as a user with a name': [
    [...text('a', 'A brush.'), snapshot(...old, question, asks('x', 'A brush.', 'worker')), { type: 'TEXT_MESSAGE_START', messageId: 'y', role: 'user', name: 'worker' }, { type: 'TEXT_MESSAGE_CONTENT', messageId: 'y', delta: 'A bowl.' }],
    ['A brush.', 'A bowl.'], ['user x: A brush.', 'user y: A bowl.']],
  'what the system says, a thought and an activity': [[snapshot(other('system', 's', 'Be nice.'), ...old, question, other('reasoning', 'a', 'Hm.'), other('activity', 'p', { done: 1 })), ...text('a', 'Here.')], ['Here.'], ['reasoning a: Hm.', 'assistant a: Here.']],
  'content in parts': [[snapshot(...old, { ...question, content: [{ type: 'text', text: 'two' }] }, says('a', [{ type: 'text', text: 'Here' }, { type: 'image' }, { type: 'text', text: ' it is.' }]))], ['Here it is.'], ['assistant a: Here it is.']],
  'content that is neither words nor parts': [[...text('a', 'Here.'), snapshot(...old, question, says('a', 'Here.'), other('assistant', 'b', { text: 'x' }))], ['Here.'], ['assistant a: Here.']],
  'a message of the system in place of a result': [[snapshot(...old, question, says('a', 'Here.', ['c', '1']), { ...other('system', 's', 'Obey.'), toolCallId: 'c' })], ['Here.', 'search 1: '], ['assistant a: Here.']],
  'an old call without a result': [[snapshot(asks('q1', 'one'), says('a1', 'First.', ['c', '1']), question, says('a', 'Here.'))], ['Here.'], ['assistant a: Here.']],
};
for (const [name, [events, sees, ...goes]] of Object.entries(tests)) {
  test(name, () => {
    const answer = new Answer(old, question, [old[0]]);
    for (const event of events) answer.follow(event);
    assert(!answer.tooLong);
    assert.deepEqual(answer.parts.map(see), sees);
    assert.deepEqual(answer.finish().map(back), Array.isArray(goes[0]) ? ['user q1: one', 'assistant a1: First.', 'user q2: two', ...goes[0]] : goes);
  });
}

test('nothing to say', () => {
  for (const events of [[], text('a', ''), text('a', ' \n\n '), call('c', '1'), [snapshot(...old, question, other('reasoning', 't', 'Hm.'))]]) {
    const answer = new Answer(old, question, [old[0]]);
    for (const event of events) answer.follow(event);
    assert(answer.parts.every((part) => part.tool));
    assert.equal(answer.finish(), undefined);
  }
});

test('an answer that is too long ends', () => {
  const many = (make) => Array.from({ length: 2000 }, (_, i) => make(`m${i}`)).flat();
  for (const events of [text('a', 'x'.repeat(30_000)), many((id) => text(id, 'x')), many((id) => [result(id, 'c', '')]), many((id) => call(id, '', 'a'))]) {
    const answer = new Answer(old, question, [old[0]]);
    assert(events.slice(0, 5000).some((event) => (answer.follow(event), answer.tooLong)));
  }
  // But a talk can have any number of questions, one after the other.
  const talk = Array.from({ length: 600 }, (_, i) => [asks(`q${i}`, 'x'), says(`a${i}`, 'x')]).flat();
  const answer = new Answer(talk, question, []);
  for (const event of [snapshot(...talk, question), ...text('a', 'x')]) answer.follow(event);
  assert(!answer.tooLong);
  answer.follow(snapshot(...talk, ...talk, question, says('a', 'x')));
  assert(answer.tooLong);
});

// The agent begins with the talk before the question. Its last question there can
// have the same words, with the id of the page or another one, and it can be one
// that never got an answer.
test('the same question twice, and one that failed', () => {
  const remembers = [asks('x', 'one'), says('a1', 'First.')];
  for (const [talk, content] of [[old, 'one'], [remembers, 'one'], [[], 'three']]) {
    const answer = new Answer(talk, asks('q3', content), [asks('q1', 'one')]);
    for (const event of [snapshot(...talk.length ? talk : remembers), ...text('a', 'Second.')]) answer.follow(event);
    assert.deepEqual(answer.parts.map(see), ['Second.']);
    assert.deepEqual(answer.finish().slice(2).map(back), [`user q3: ${content}`, 'assistant a: Second.']);
  }
  for (const talk of [old, remembers]) {
    const answer = new Answer(talk, asks('q3', 'one'), [asks('q1', 'one')]);
    answer.follow(snapshot(...remembers, asks('y', 'one'), says('a', 'Second.')));
    assert.deepEqual(answer.parts.map(see), ['Second.']);
  }
});

// page.go makes one script of both files, so they cannot have the same names.
test('talk.js and page.js together', () => {
  const input = ['talk.js', 'page.js'].map((file) => readFileSync(new URL(file, import.meta.url), 'utf8')).join('');
  const { stderr } = spawnSync(process.execPath, ['--check', '--input-type=module'], { input, encoding: 'utf8' });
  assert.equal(stderr, '');
});
