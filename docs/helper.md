# The shop's helper

At the bottom right of every page of the shop, people can ask for something in their own words. What the
helper finds goes into their cart with one click. Its answer can also end with a link to a list. They
open it, put the things into their cart, and order them themselves. The start page,
http://localhost:8080/api/, has the helper as well. It is there even if the other pages are not.

There are two kinds of helper:

- **The one that is built in.** It is no AI, only a few rules, and it says so. It looks for products,
  tells their price and whether they are in stock, and keeps a list of what somebody takes. It answers
  when nothing else is set.
- **An agent of yours**, written with any framework that speaks
  [AG-UI](https://github.com/ag-ui-protocol/ag-ui) 1.0 over HTTP. That is a protocol between an agent and
  the page that shows its answers. If yours runs on this machine, start the shop like this:

  ```sh
  MUSHOP_HELPER=http://host.docker.internal:8090 docker compose up
  ```

  [services.md](services.md) says more about this address. The shop asks at exactly the address that you
  write, so give the whole path, and a slash at the end if the agent has one there.
  `MUSHOP_HELPER=http://localhost:8090 go run .` starts the shop without its pages, and there nobody can
  order.

`MUSHOP_HELPER=none` is a shop without a helper.

The helper refuses questions from the pages of other sites, so the shop has to know its own address. On
`localhost` it does. Everywhere else, set `MUSHOP_PUBLIC_URL` to the address that people open. At any
other address the shop has no chat, and the log says so.

## What your agent has to do

1. **Answer in AG-UI.** Each question is a `POST` with a `RunAgentInput`. The talk so far is in its
   `messages`, because the shop keeps nothing of it, and your messages in it have the ids that you gave
   them. If all of it is longer than 64 kB, the pages leave out the oldest questions with their answers.
   Those of the shop leave out the calls of tools first. After an answer that did not come to its end, the
   next question has a new `threadId`. The answer has status 200 and is a stream of events,
   `text/event-stream`, like this one:

   ```
   data: {"type":"RUN_STARTED","threadId":"t-1","runId":"r-1"}

   data: {"type":"TEXT_MESSAGE_START","messageId":"m-1","role":"assistant"}

   data: {"type":"TEXT_MESSAGE_CONTENT","messageId":"m-1","delta":"I found the Morning Purr Brush."}

   data: {"type":"TEXT_MESSAGE_END","messageId":"m-1"}

   data: {"type":"RUN_FINISHED","threadId":"t-1","runId":"r-1"}
   ```

   The two ids at the beginning and the end are those of the question. The pages show texts, and the start
   page the calls of tools as well. A `MESSAGES_SNAPSHOT` takes the place of all that was said, so put the
   whole talk into it. The pages pass over all other events. They show plain text, so tell your model to
   write no Markdown. They have no tools of their own, and they cannot answer an interrupt.
2. **Shop over MCP** at `/api/ucp/mcp`, like every AI assistant. [assistants.md](assistants.md) says how.
   No tool there can order. About the visitor your agent knows only what they write.
3. **Name what you found** by its title or its id, as the shop writes them. The pages of the shop show such
   a product with its picture, its price and a button for the cart. A title or an id of one single word
   does not count, because that word can mean anything.
4. **End with the link** if you have put something together. `create_checkout` answers with a
   `continue_url`. Put it into the text. The pages make a button of it, and they show no single products
   then, or somebody could take them twice.

The links begin with `MUSHOP_PUBLIC_URL`, the address that people open. Without it they begin with the
address that your agent calls, if that is on `localhost`. For any other the shop makes no links, because
nobody knows whether people can open it.

## What the shop does

It is only the way to your agent. It chooses no tools, knows no model and has no setting for a key.

- It refuses questions from web pages of other sites. Its own pages are those on `localhost` and at
  `MUSHOP_PUBLIC_URL`. A program that is no browser can always ask, so limit in front of the shop how
  often one visitor can call.
- It checks that a question is JSON with a `threadId`, a `runId` and at least one message, and not longer
  than 64 kB. It refuses messages with the role `system` or `developer`. Then it passes the question on as
  it came. All of it comes from the browser, also what your agent is said to have answered before. If your
  agent keeps talks by `threadId`, do not take it as proof of who is asking.
- It sends your agent no cookie, no sign-in and no address of the visitor. It does send the ids that
  connect the logs: `X-Request-Id`, `traceparent` and `tracestate`.
- It hands each event to the visitor as soon as it is there.
- It closes the connection to your agent when the visitor leaves.

| Limit | |
|---|---|
| questions at the same time, from everybody together | 4 |
| questions a day, from everybody together | 200, or `MUSHOP_HELPER_RUNS`. With 0 there is no chat |
| until the first event of an answer | 10 seconds |
| for a whole answer | 2 minutes and 8 MB |
| for one event | 1 MB |
| for the text of an answer, on the pages | 20,000 characters, and 500 lines on those of the shop |
| for the rest of an answer, on the pages | 1,000 messages and calls of tools |

A question counts even if your agent fails. A day begins at midnight UTC. The program counts in its
memory: after a restart it begins at 0, and a second copy of the shop counts for itself.

If your agent is slower, or answers with anything but a stream of events, the visitor reads "The helper
does not answer. Try again later." If it breaks off, they read "The helper could not finish its answer.
Try again later.", and after two minutes "The helper took too long. Try again with a simpler question."
The reason is in the log of the shop, with the message of your `RUN_ERROR` if you send one.

The shop does not sign in to your agent. So keep the agent where only the shop can reach it. Everybody
who can open the page can ask it something: set a spending limit where you get your model. And because your
agent reads what strangers write, it is better off without the key of your model and without a way to the
internet. [The example](../examples/agent/README.md#no-key-for-the-agent) keeps the key in a small program of
its own, the door to the model. Your agent can use that one, too, if it takes the place of the example in
[compose.yaml](../compose.yaml) or in [the cluster](kubernetes.md#a-language-model-behind-the-chat).

A proxy in front of the shop has to let an answer take two minutes, and must not hold the events back.

## Try it with the example

[examples/agent](../examples/agent) is a small agent that does all this. It works without a model, and
with one.

```sh
MUSHOP_HELPER=http://agent:8090 docker compose --profile agent up
```

Its [README](../examples/agent/README.md) says how to start it without Docker, and how to connect a
model. [kubernetes.md](kubernetes.md#a-language-model-behind-the-chat) has it in a cluster.

## Other frameworks

Agents made with LangGraph (`ag-ui-langgraph` 0.1), Pydantic AI (2.83) and Google's Agent Development Kit
(`ag-ui-adk` 0.15) have been tried on the start page, each with its framework's own adapters for AG-UI
and MCP. A few rules stood in for the model. They found a product, made the list, and went on with a
second question.

With LangGraph, make the agent with `emit_raw_events=False`. Otherwise it sends about a kilobyte for each
word.
