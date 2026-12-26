// The talk with an agent, as AG-UI 1.0 wants it. Nothing here knows the page, so
// that it can be tested alone: node --test internal/page/talk_test.mjs

// An Answer is a talk while an agent answers the last question in it. Every
// event changes the talk in the way that AG-UI says. All ids stay as the agent
// gave them, because some agents remember the talk and add only what is new.
export class Answer {
  #talk;
  #before; // the size of the talk without the answer
  #since; // where the answer begins, directly behind the question
  #question;
  #earlier; // all that was there before, also questions without an answer
  #open = new Set(); // the ids of texts and calls that are still being written
  #chunks = {}; // the text or call that each agent writes in chunks

  // asked has all questions of the page before this one, with the ids of the page.
  constructor(talk, question, asked) {
    this.#talk = [...talk, question];
    this.#before = size(this.#talk);
    this.#since = this.#talk.length;
    this.#question = question;
    this.#earlier = [...asked, ...talk];
  }

  follow({ type, messageId, role, name, toolCallId, toolCallName, parentMessageId, delta = '', content, messages, subagentRunId: agent = '' }) {
    // The next event of an agent ends what it writes in chunks. Not listed here are
    // events that do not count, and those that AG-UI does not know.
    if (/^(TEXT|TOOL|REASON|STEP|STATE|CUSTOM|SUBAGENT)(?!.*(CHUNK|ENCRYPTED))/.test(type)) delete this.#chunks[agent];
    if (type === 'REASONING_MESSAGE_CHUNK') this.#id(type, messageId, agent); // a thought can take the place of a text
    if (type.startsWith('TEXT_MESSAGE_')) {
      const message = this.#message(this.#id(type, messageId, agent), role, name);
      message.content = plain(message.content) + delta;
    } else if (type === 'TOOL_CALL_RESULT') {
      this.#talk.push({ id: messageId, role: 'tool', toolCallId, content });
    } else if (type.startsWith('TOOL_CALL_')) {
      const call = this.#call(this.#id(type, toolCallId, agent), toolCallName, parentMessageId);
      if (call) call.function.arguments += delta;
    } else if (type === 'MESSAGES_SNAPSHOT') {
      // The whole talk as the agent has it, in place of the one here. If its model
      // does not stream, the words of the answer are only in it. What is still
      // being written can be missing in it.
      const open = this.#said.filter((one) => [one, ...one.toolCalls ?? []].some(({ id }) => this.#open.has(id)));
      this.#chunks = {}; // it ends the chunks of every agent
      this.#talk = messages;
      this.#since = this.#find() + 1;
      this.#talk.push(...open.filter((one) => !this.#said.some(({ id }) => id === one.id)));
    }
  }

  // parts is what a person sees of the answer: texts, and calls of tools with
  // their results.
  get parts() {
    const said = this.#said;
    return said.filter(speaks).flatMap((one) => [
      { text: plain(one.content) },
      ...(one.toolCalls ?? []).map((call) => ({ tool: call.function.name, input: call.function.arguments, output: plain(result(said, one, call)?.content) })),
    ]).filter((part) => part.tool || part.text?.trim());
  }

  // tooLong tells whether there is more than anybody reads.
  get tooLong() {
    const letters = this.#said.filter(speaks).reduce((sum, one) => sum + plain(one.content).length, 0);
    return letters > 20_000 || size(this.#talk) - this.#before > 1000;
  }

  // finish returns the whole talk for the next question, or nothing if the agent
  // had nothing to say.
  finish() {
    return tidy(this.#said).some(speaks) ? tidy(this.#talk) : undefined;
  }

  get #said() { return this.#talk.slice(this.#since); }

  // #id returns the id of the text or call that an event is about. A chunk can
  // come without one. Then it goes on with what the same agent writes in chunks,
  // or else with what another one does.
  #id(type, id, agent) {
    if (type.endsWith('_START')) this.#open.add(id);
    if (type.endsWith('_END')) this.#open.delete(id);
    if (!type.endsWith('_CHUNK')) return id;
    const kind = type.slice(0, 4), chunks = Object.values(this.#chunks);
    if (id && !chunks.some((one) => one.kind === kind && one.id === id)) this.#chunks[agent] = { kind, id };
    return id ?? [this.#chunks[agent], ...chunks].find((one) => one?.kind === kind)?.id;
  }

  // #message returns the message with this id, or a new one.
  #message(id, role = 'assistant', name) {
    const found = this.#said.findLast((one) => one.id === id && !['tool', 'reasoning'].includes(one.role));
    if (!found) this.#talk.push({ id, role, ...name && { name } });
    return found ?? this.#talk.at(-1);
  }

  // #call returns the call with this id that has no result yet, or a new one. A
  // message can have a text and several calls.
  #call(id, name, parent) {
    const said = this.#said;
    const open = said.flatMap((one) => (one.toolCalls ?? []).filter((call) => call.id === id && !result(said, one, call))).at(-1);
    if (open || !name) return open;
    const call = { id, type: 'function', function: { name, arguments: '' } };
    if (!parent) this.#talk.push({ id, role: 'assistant', toolCalls: [call] });
    else (this.#message(parent).toolCalls ??= []).push(call);
    return call;
  }

  // #find returns where the question stands in a talk that came from the agent.
  // Many agents have ids of their own, so that only the words can tell, and some
  // write the question in another way: then it is the last one. If that is an
  // earlier one, the agent has not come to this one yet, and it goes to the end.
  // A user with a name is an agent, unless the id is that of a question.
  #find() {
    const { id, content } = this.#question;
    const isOld = (one, byWords) => this.#earlier.some((old) => old.id === one.id || byWords && plain(old.content) === plain(one.content));
    const users = this.#talk.filter((one) => one.role === 'user' && (!one.name || one.id === id || this.#earlier.some((old) => old.id === one.id && !speaks(old))));
    const found = users.findLast((one) => one.id === id)
      ?? users.findLast((one) => plain(one.content) === content && !isOld(one))
      ?? users.slice(-1).find((one) => !isOld(one, true));
    if (!found) this.#talk.splice(users.length ? this.#talk.length : 0, 0, this.#question);
    return this.#talk.indexOf(found ?? this.#question);
  }
}

// size returns how many messages and calls of tools a talk has.
function size(talk) { return talk.reduce((sum, one) => sum + 1 + (one.toolCalls?.length ?? 0), 0); }

// speaks tells whether a message has the words of an agent. If several work
// together, some pass on what they found as a user with a name.
function speaks(one) { return one.role === 'assistant' || one.role === 'user' && !!one.name; }

// plain returns the words of a message, which can come in parts. Some agents send
// something else as the result of a call.
function plain(content) {
  if (Array.isArray(content)) return content.map((part) => part?.text).join('');
  return typeof content === 'string' ? content : '';
}

// result returns the result of a call that is in this message. Some agents give
// every call the same id, so it is the first one behind the call.
function result(talk, message, call) {
  return talk.slice(talk.indexOf(message) + 1).find((one) => one.role === 'tool' && one.toolCallId === call.id);
}

// tidy puts a talk into a form after which every agent can go on: the results
// directly behind their calls, no call without a result, and nothing empty. What
// the system said stays out too, because the shop does not take it from a page.
function tidy(talk) {
  return talk.flatMap((one) => {
    const { toolCalls = [], ...message } = one;
    const calls = toolCalls.filter((call) => result(talk, one, call));
    if (calls.length) return [{ ...message, toolCalls: calls }, ...calls.map((call) => result(talk, one, call))];
    return ['user', 'reasoning'].includes(one.role) || one.role === 'assistant' && plain(one.content).trim() ? message : [];
  });
}
