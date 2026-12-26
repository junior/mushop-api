// The shop's helper on the start page. talk.js, which stands in front of this in
// the page, knows what the agent has said, and this shows it.
const form = document.querySelector('#ask');
const field = document.querySelector('#question');
const page = document.querySelector('#talk');
const newId = () => Math.random().toString(36).slice(2); // crypto.randomUUID works only with https or on localhost
let thread = newId();
const asked = []; // all questions
let talk = []; // what the agent gets with the next one
let busy = false;

form.addEventListener('submit', (event) => {
  event.preventDefault();
  ask(field.value.trim());
});
for (const example of form.querySelectorAll('.examples button')) {
  example.addEventListener('click', () => ask(example.textContent));
}

// Refusal is an error with a sentence for the person.
class Refusal extends Error {}

async function ask(text) {
  if (busy || !text) return;
  busy = true;
  page.setAttribute('aria-busy', 'true');
  field.value = '';
  page.append(node('p', text, 'question'));
  try {
    talk = await listen({ id: newId(), role: 'user', content: text });
  } catch (error) {
    // Nothing of this goes into the talk, so the next question starts from a good
    // one. Some agents remember a talk by its id, so it gets a new one.
    thread = newId();
    page.append(node('p', error instanceof Refusal && error.message || 'The answer did not get through. Try again.', 'trouble'));
    field.value ||= text;
  }
  page.setAttribute('aria-busy', 'false');
  busy = false;
}

// listen asks the helper, shows the answer as it comes, and returns the talk
// with it.
async function listen(question) {
  const answer = new Answer(talk, question, asked);
  asked.push(question);
  const response = await fetch('/api/helper', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'text/event-stream' },
    body: pack([...talk, question]),
    signal: AbortSignal.timeout(130_000), // the shop itself gives up after two minutes
  });
  if (!response.ok) throw new Refusal((await response.json()).message);

  const shown = []; // the elements of the answer
  try {
    for await (const event of events(response.body)) {
      if (event.type === 'RUN_ERROR') throw new Refusal(event.message);
      if (event.type === 'RUN_FINISHED') {
        if ((event.outcome?.type ?? 'success') !== 'success') throw new Refusal('The helper stopped before it was done. Ask for one thing at a time.');
        const whole = answer.finish();
        if (!whole) throw new Refusal('The helper had nothing to say. Ask in other words.');
        return whole;
      }
      answer.follow(event);
      if (!/^(TEXT|TOOL|MESSAGES)_/.test(event.type)) continue; // no others change the answer
      show(answer.parts, shown);
      if (answer.tooLong) throw new Refusal('The answer got too long, so it ends here.');
    }
    throw new Error('the stream has no end');
  } finally {
    for (const one of shown) if (one.localName === 'p') link(one);
  }
}

// show makes the elements of an answer the same as its parts. What has not
// changed stays as it is, so that people can open a call and select a text.
function show(parts, shown) {
  parts.forEach(({ text, tool, input, output }, i) => {
    const [tag, kind, ...lines] = tool ? ['details', 'call', `Tool: ${tool}`, input, output] : ['p', 'text', text];
    if (shown[i]?.localName !== tag) {
      const element = node(tag, '', kind);
      if (shown[i]) shown[i].replaceWith(element);
      else page.append(element);
      shown[i] = element;
    }
    if (shown[i].textContent === lines.join('')) return;
    if (tool) shown[i].replaceChildren(...lines.map((line, n) => node(n ? 'pre' : 'summary', line)));
    else shown[i].textContent = text;
  });
  for (const one of shown.splice(parts.length)) one.remove();
}

// events reads a stream of server-sent events. An empty line ends an event.
async function* events(body) {
  const reader = body.pipeThrough(new TextDecoderStream()).getReader();
  try {
    let rest = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      const blocks = (rest + value).split(/\r?\n\r?\n/);
      rest = blocks.pop();
      for (const block of blocks) {
        const data = block.split(/\r?\n/).filter((line) => line.startsWith('data:')).map((line) => line.slice(5));
        if (data.length) yield JSON.parse(data.join('\n'), (_, value) => value ?? undefined); // some agents send null for what they do not have
      }
    }
  } finally {
    reader.cancel().catch(() => {}); // it may be broken already
  }
}

// pack makes the request. The shop reads 64 kB at most, so the oldest questions
// are left out if there is more. The empty fields are for agents that refuse a
// question without them, and many refuse half an emoji, with which an earlier
// answer may have ended.
function pack(messages) {
  const empty = { tools: [], context: [], state: {}, forwardedProps: {} };
  const whole = (_, value) => value?.toWellFormed?.() ?? value;
  const body = new TextEncoder().encode(JSON.stringify({ protocolVersion: '1.0', threadId: thread, runId: newId(), messages, ...empty }, whole));
  const next = messages.findIndex((message, i) => i > 0 && message.role === 'user');
  return body.length > 64 * 1024 && next > 0 ? pack(messages.slice(next)) : body;
}

// node makes an element. Everything goes into the page as text, never as HTML.
function node(tag, text, name = '') {
  const element = document.createElement(tag);
  element.textContent = text;
  element.className = name;
  return element;
}

// link turns the addresses of lists into links, and no others. All of them lead
// into this shop, under the name at which it is open.
function link(element) {
  const pieces = element.textContent.split(/https?:\/\/[^\s/]+(\/api\/checkout\/[\w-]+)/);
  element.replaceChildren(...pieces.map((piece, i) => {
    if (i % 2 === 0) return piece;
    const a = node('a', 'Open the list', 'button');
    a.href = piece;
    a.target = '_blank'; // so that the talk is still there afterwards
    return a;
  }));
}

// Under an address that the shop does not know, it would refuse every question.
const known = await fetch('/api/config').then((answer) => !answer.ok || answer.json().then(({ chat }) => chat)).catch(() => true);
if (known) form.hidden = false;
else form.closest('.helper').remove();
