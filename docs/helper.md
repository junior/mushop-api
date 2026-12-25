# The shop's helper

On the start page, http://localhost:8080/api/, people can ask for something in their own words. The
answer can end with a link to a list. They open it, put the things into their cart, and order them
themselves.

There are two kinds of helper:

- **The one that is built in.** It is no AI, only a few rules, and it says so. It looks for products,
  tells their price and whether they are in stock, and makes a list. It answers when nothing else is set.
- **An agent of yours**, written with any framework that speaks
  [AG-UI](https://github.com/ag-ui-protocol/ag-ui) 1.0 over HTTP. That is a protocol between an agent and
  the page that shows its answers. If yours runs on this machine, start the shop like this:

  ```sh
  MUSHOP_HELPER=http://host.docker.internal:8090 docker compose up
  ```

  [services.md](services.md) says more about this address. `MUSHOP_HELPER=http://localhost:8090 go run .`
  starts the shop without its pages, and there nobody can order.

## What your agent has to do

1. **Answer in AG-UI.** Each question is a `POST` with a `RunAgentInput`. The talk so far is in its
   `messages`, because the shop keeps nothing of it, and your messages in it have the ids that you gave
   them. If all of it is longer than 64 kB, the page leaves out the oldest questions with their answers.
   The answer has status 200 and is a stream of events, `text/event-stream`. It begins with `RUN_STARTED`
   and ends with `RUN_FINISHED`. The page shows texts and the calls of tools. A `MESSAGES_SNAPSHOT` takes
   the place of all that was said, so put the whole talk into it. The page passes over all other events. It
   shows plain text, so tell your model to write no Markdown. It has no tools of its own, and it cannot
   answer an interrupt.
2. **Shop over MCP** at `/api/ucp/mcp`, like every AI assistant. [assistants.md](assistants.md) says how.
   No tool there can order. About the visitor your agent knows only what they write.
3. **End with the link.** `create_checkout` answers with a `continue_url`. Put it into the text. The page
   makes a button of it.

The links begin with `MUSHOP_PUBLIC_URL`, the address that people open. Without it they begin with the
address that your agent calls, if that is on `localhost`. For any other the shop makes no links, because
nobody knows whether people can open it.

## What the shop does

It is only the way to your agent. It chooses no tools, knows no model and has no setting for a key.

- It refuses questions from web pages of other sites. Its own page is the one on `localhost` or at
  `MUSHOP_PUBLIC_URL`.
- It checks that a question is JSON with a `threadId`, a `runId` and at least one message, and not longer
  than 64 kB. It refuses messages with the role `system` or `developer`. Then it passes the question on as
  it came. All of it comes from the browser, also what your agent is said to have answered before. If your
  agent keeps talks by `threadId`, do not take it as proof of who is asking.
- It sends your agent no cookie, no sign-in and no address of the visitor. It does send the ids that
  connect the logs: `X-Request-Id`, `traceparent` and `tracestate`.
- It hands each event to the page as soon as it is there.
- It closes the connection to your agent when the visitor leaves.

| Limit | |
|---|---|
| questions at the same time, from everybody together | 4 |
| questions a day, from everybody together | 200, or `MUSHOP_HELPER_RUNS` |
| until the first event of an answer | 10 seconds |
| for a whole answer | 2 minutes and 8 MB |
| for one event | 1 MB |

A question counts even if your agent fails. A day begins at midnight UTC. The program counts in its
memory: after a restart it begins at 0, and a second copy of the shop counts for itself.

If your agent is slower, breaks off, or answers with anything but a stream of events, the visitor reads
"The helper does not answer. Try again later." The reason is in the log of the shop, with the message of
your `RUN_ERROR` if you send one.

The shop does not sign in to your agent. So keep the agent where only the shop can reach it. Everybody
who can open the page can ask it something: set a spending limit where you get your model.

A proxy in front of the shop has to let an answer take two minutes, and must not hold the events back.

## Try it with the example

[examples/agent](../examples/agent) is a small agent that does all this. It works without a model, and
with one.

```sh
MUSHOP_HELPER=http://agent:8090 docker compose --profile agent up
```

Its [README](../examples/agent/README.md) says how to start it without Docker, and how to connect a
model.

## Other frameworks

Agents made with LangGraph (`ag-ui-langgraph` 0.1), Pydantic AI (2.83) and Google's Agent Development Kit
(`ag-ui-adk` 0.15) have been tried on the start page, each with its framework's own adapters for AG-UI
and MCP. A few rules stood in for the model. They found a product, made the list, and went on with a
second question.

With LangGraph, make the agent with `emit_raw_events=False`. Otherwise it sends about a kilobyte for each
word.
