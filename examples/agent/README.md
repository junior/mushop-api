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

You can take any model that can use tools at an OpenAI-compatible `/chat/completions`, on your machine or
elsewhere. For example:

```sh
MODEL_URL=http://localhost:8000/v1 MODEL_NAME=name-of-the-model go run ./examples/agent
```

Some newer models of OpenAI can use tools only at `/responses`, which this example does not ask.

With Docker, write the settings into a file, for example `model.env`, one in each line and without
quotation marks. For a container, your machine is not `localhost` but `host.docker.internal`. On Linux, a
model on your machine then has to listen on `0.0.0.0`. If the model runs in a container, too, publish its port
and use the same address. Or write it into [compose.yaml](../../compose.yaml) as a service with
`networks: [model]`. Then its address begins with the name of the service, like `http://my-model:8000/v1`.

```sh
MUSHOP_HELPER=http://agent:8090 docker compose --env-file model.env --profile agent up
```

[A cluster](../../docs/kubernetes.md#a-language-model-behind-the-chat) takes the same file, but it cannot
reach a model on your machine.

| Name | Default | |
|---|---|---|
| `MUSHOP_MCP` | `http://localhost:8080/api/ucp/mcp` | where the agent shops |
| `MODEL_URL` | | the address of the model, without `/chat/completions` at the end |
| `MODEL_NAME` | | its name. Without it, the two rules answer |
| `MODEL_KEY` | | if the model wants one. It never goes into the log |
| `AGENT_LISTEN` | `localhost:8090`, in the image `:8090` | where the agent waits for questions |

One question can ask the model up to eight times. With the 200 questions a day that the shop allows, that
can be 1600 calls. Set a spending limit where you get the model, or a smaller `MUSHOP_HELPER_RUNS`.

The agent knows no sign-in: whoever reaches its port can use your model. So without Docker it listens on
your machine only, and with Docker the port is not published.

## No key for the agent

An agent reads what strangers write, and nobody can promise what a model makes of it. So with Docker and in
a cluster, the agent has no key and no way to the internet. The same program runs a second time, as the door
to the model:

    visitor -> shop -> agent -> door -> model

The door has the key. It takes nothing but questions for the model in `MODEL_NAME`, at
`POST /chat/completions`, and sends them to `MODEL_URL` and nowhere else.

Some things remain:

- Whoever takes over the agent can ask your model as often as they like. A question can also use what your
  provider has besides: a search on the internet, pictures from any address, sometimes even another model. What
  visitors write could get out that way. So set a spending limit. If your provider has keys that can do less,
  take such a key.
- In a cluster, the network plugin has to enforce the rules. Even then, the agent can look up names on the
  internet and reach the node that it runs on.

If the chat gives no answer, look into both logs: `docker compose logs door agent`. A `status=400` is mostly a
model, or a server for it, that cannot use tools, `401` a wrong key, `404` a wrong address or name of the model,
and `429` a limit of your provider.

An agent of your own can use the door, too. For it, `http://door:8090` is an OpenAI-compatible address,
without `/v1`, for the one model in `MODEL_NAME`. It wants no key. Many frameworks insist on one: give them any
word. The door knows only `/chat/completions`, so choose that if your framework would rather ask at
`/responses`. A question at another path gets a `404`, and the log of the door does not mention it.

The easiest way is to change the service `agent` in [compose.yaml](../../compose.yaml): write your image
behind `image:`. It has to listen on port 8090 and answer at `/`. If it has to write files, add
`tmpfs: [/tmp]`, as the service `storefront` has it. If it has to reach more than the shop and the door, add
the network `default`. [A cluster](../../docs/kubernetes.md#a-language-model-behind-the-chat) can take it, too.

## Make it yours

| File | |
|---|---|
| `main.go` | AG-UI: reads a question and sends the events of the answer |
| `shop.go` | MCP: asks the shop for its tools, and calls them |
| `model.go` | what the model is told, and how it gets to an answer |
| `door.go` | the door to the model: the program with the argument `door` |
| `rules.go` | the answer without a model |

These files need nothing but Go, so you can copy them. Only the tests use the rest of the repository.

The program keeps nothing: each question comes with everything that was said before. The model has a
minute for each reply. It can ask for tools eight times, and each time for up to eight. The text of a
reply comes in one piece. The shop closes the connection after two minutes.
