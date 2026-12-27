# An example of an agent

It answers as the shop's helper: the shop sends it a question in AG-UI, it shops over MCP like every AI
assistant, and it answers with a link. A model chooses the tools. Without a model two rules do, which is
enough to see that everything is connected.

## Try it

With Go, in two terminals, both in the top folder of the repository:

```sh
go run ./examples/agent
```

```sh
MUSHOP_HELPER=http://localhost:8090 go run .
```

With Docker:

```sh
MUSHOP_HELPER=http://agent:8090 docker compose --profile agent up
```

Then open http://localhost:8080 and ask the helper for a brush under 15 dollars.

## With a model

You can take any model that can use tools and has an OpenAI-compatible address, on your machine or
elsewhere. For example:

```sh
MODEL_URL=http://localhost:8000/v1 MODEL_NAME=name-of-the-model go run ./examples/agent
```

With Docker, write the settings into a file, for example `model.env`, one in each line and without
quotation marks. For an agent in a container, your machine is not `localhost` but `host.docker.internal`.

```sh
MUSHOP_HELPER=http://agent:8090 docker compose --env-file model.env --profile agent up
```

[A cluster](../../docs/kubernetes.md#a-language-model-behind-the-chat) takes the same file, but it cannot
reach a model on your machine.

| Name | Default | |
|---|---|---|
| `MUSHOP_MCP` | `http://localhost:8080/api/ucp/mcp` | where the agent shops |
| `MODEL_URL` | | the address of the model, without `/chat/completions` at the end |
| `MODEL_NAME` | | goes together with `MODEL_URL` |
| `MODEL_KEY` | | if the model wants one. It never goes into the log |
| `AGENT_LISTEN` | `localhost:8090`, in the image `:8090` | where the agent waits for questions |

One question can ask the model up to eight times. With the 200 questions a day that the shop allows, that
can be 1600 calls. Set a spending limit where you get the model, or a smaller `MUSHOP_HELPER_RUNS`.

The agent knows no sign-in: whoever reaches its port can use your model. So without Docker it listens on
your machine only, and with Docker the port is not published.

## Make it yours

| File | |
|---|---|
| `main.go` | AG-UI: reads a question and sends the events of the answer |
| `shop.go` | MCP: asks the shop for its tools, and calls them |
| `model.go` | what the model is told, and how it gets to an answer |
| `rules.go` | the answer without a model |

These files need nothing but Go, so you can copy them. Only the test uses the rest of the repository.

The program keeps nothing: each question comes with everything that was said before. The model has a
minute for each reply. It can ask for tools eight times, and each time for up to eight. The text of a
reply comes in one piece. The shop closes the connection after two minutes.
