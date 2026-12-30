# MuShop API

The shop behind the [MuShop storefront](https://github.com/junior/mushop-storefront), in one small
program. By itself it is a whole demo shop for cats: products with pictures, carts, sign-in, orders,
all made up. Every part of it can be answered by a service of yours instead, and AI assistants can
shop in it too.

![A talk with the helper of the shop, and the list that it made for a person](docs/shop.jpg)

```mermaid
flowchart LR
  people([People]) --> shop
  assistants([AI assistants]) -->|UCP, over MCP or HTTP| shop
  shop[mushop-api<br>the rules of the shop]
  shop --> pages[storefront<br>the pages]
  shop --> catalogue[catalogue<br>sample or service]
  shop --> cart[cart<br>sample or service]
  shop --> customer[customer<br>sample or service]
  shop --> order[order<br>sample or service]
  shop -->|AG-UI| helper[helper<br>sample or AI agent]
  helper -->|MCP| shop
```

It is a demo: nothing is paid and nothing is sent. Do not use a real password, card or address.

## Start it

```sh
docker compose up
```

The first time, this downloads two small images from ghcr.io. With `REGISTRY=docker.io/mushop` in front of the
command, they come from Docker Hub.

Then open http://localhost:8080 and sign in as `coolcat` with the password `coolcat`, or register somebody new.
At the bottom right of every page you can ask the helper of the shop.
http://localhost:8080/api/ shows what is running, and has the helper, too. If port 8080 is taken:
`PORT=9000 docker compose up`. To remove the containers again, use the same command with `down` in place
of `up`.

Without the pages, Go alone is enough:

```sh
go run .
```

To work on the pages, start them from a checkout of
[the storefront](https://github.com/junior/mushop-storefront#start-it) with `npm start`, and say where
they are:

```sh
MUSHOP_STOREFRONT=http://localhost:3000 go run .
```

It needs no database, no account and no key. All three ways open the shop for your own machine only.
Before you let others in, read [SECURITY.md](SECURITY.md).

## Let an assistant shop

Any AI assistant that speaks the Model Context Protocol (MCP) can connect to
`http://localhost:8080/api/ucp/mcp`. For example:

```sh
claude mcp add --transport http mushop http://localhost:8080/api/ucp/mcp
```

Then ask it: "Find a brush under 15 dollars and put together a purchase for me." It answers with a
link. You open it, put the things into your cart, and order them yourself. No tool of the shop can order.

The shop follows the Universal Commerce Protocol (UCP), so other assistants and programs find their way
too. More about this in [docs/assistants.md](docs/assistants.md).

## Use your own services

Four settings say who answers: `MUSHOP_CATALOGUE`, `MUSHOP_CART`, `MUSHOP_CUSTOMER` and
`MUSHOP_ORDER`. Each is `sample` or the address of a service. To see it at work, with the program
itself in all four roles and other products in the catalogue:

```sh
docker compose -f compose.yaml -f compose.split.yaml up
```

[docs/services.md](docs/services.md) says what a service has to answer, with a complete small one.
[mushop-catalogue](https://github.com/junior/mushop-catalogue) is one for the catalogue, with PostgreSQL.

The pages can be yours too: `MUSHOP_STOREFRONT` takes any web server, and
[api/storefront.openapi.json](api/storefront.openapi.json) has the calls for its pages. Only the chat is
not in it: `POST /api/helper` speaks AG-UI, see [docs/helper.md](docs/helper.md).

## Use your own agent

The helper of the shop follows a few rules and is no AI. `MUSHOP_HELPER` puts a real agent in its place,
written with any framework that speaks [AG-UI](https://github.com/ag-ui-protocol/ag-ui). See
[docs/helper.md](docs/helper.md). You can begin with [the example](examples/agent): it takes any language
model that can use tools at an OpenAI-compatible `/chat/completions`.

## Run it in a cluster

```sh
kubectl apply -k "https://github.com/junior/mushop-api/deploy/kubernetes/base?ref=v0.2.0"
kubectl -n mushop wait --for=condition=Available deployment --all --timeout=5m
kubectl -n mushop port-forward service/mushop-api 8080:80
```

[docs/kubernetes.md](docs/kubernetes.md) goes on from there: with your own images, a language model behind
the chat, the parts as services, and a gateway that decides which tools an assistant may use. If you like
Helm better, [its chart](https://github.com/junior/mushop-helm) starts the same.

## Make your own images

After a change to the program, this builds it and starts the shop with it:

```sh
docker compose up --build
```

`STOREFRONT=../mushop-storefront docker compose up --build` takes the pages from your checkout of the
storefront as well. `docker compose pull` brings the published images back.

To push both images to a registry of yours, give them names of yours:

```sh
REGISTRY=docker.io/you TAG=1.0 docker compose build --push
```

With `--profile agent` in front of `build`, the image of the example agent comes along. Its door to the model is
the same image.

Such images fit the processor of the machine that builds them. If they have to run on another one, say so:
`DOCKER_DEFAULT_PLATFORM=linux/amd64` in front makes them for most clusters, also on a Mac with Apple
silicon.

GitHub can do it for you, for both processors. Fork this repository and switch on its workflows under
"Actions". Then push a tag with the newest version in [CHANGELOG.md](CHANGELOG.md) and a word of yours,
like `v0.2.0-mine.1`, and the images are `ghcr.io/your-name/mushop-api:0.2.0-mine.1` and
`ghcr.io/your-name/mushop-agent:0.2.0-mine.1`. They come only if all tests pass. Push only the tag, because the
workflow makes the release itself. If others cannot get the images, make them public in their settings on
GitHub. The pages have
[the same in their repository](https://github.com/junior/mushop-storefront#make-your-own-image).

For Docker Hub as well, make public repositories `mushop-api` and `mushop-agent` there, and a token that may
read and write. Then open "Secrets and variables" and "Actions" in the settings of your fork. Add the token as
the secret `DOCKERHUB_TOKEN`, and your name on Docker Hub as the variable `DOCKERHUB_USERNAME`. For a version
that is out already, run the workflow "Docker Hub" under "Actions".

GitHub signs where our images come from. This checks it:
`gh attestation verify oci://ghcr.io/junior/mushop-api:latest --repo junior/mushop-api`

## Settings

All are environment variables, and all can be left out. With Docker, [compose.yaml](compose.yaml) says
which of them come from your shell. Write the others into it.

| Name | Default | |
|---|---|---|
| `MUSHOP_STOREFRONT` | | the web server with the pages |
| `MUSHOP_PUBLIC_URL` | | where people open the shop, like `https://shop.example.com`. Needed for the links and the helper when that is not localhost |
| `MUSHOP_CATALOGUE` | `sample` | or the address of a service |
| `MUSHOP_CART` | `sample` | or the address of a service |
| `MUSHOP_CUSTOMER` | `sample` | or the address of a service |
| `MUSHOP_ORDER` | `sample` | or the address of a service |
| `MUSHOP_PRODUCTS` | | a folder with other sample products, like [examples/catalogue](examples/catalogue) |
| `MUSHOP_HELPER` | `sample` | or the address of an AG-UI agent, or `none`: no helper at all |
| `MUSHOP_HELPER_RUNS` | `200` | how many questions a day that agent gets, from everybody together |
| `MUSHOP_SECRET` | a new one at each start | signs the cookies, at least 32 characters |
| `MUSHOP_SERVE` | `shop` | or `catalogue`, `cart`, `customer`, `order`: be only this part, as a service |
| `MUSHOP_LISTEN` | `localhost:8080`, in the image `:8080` | where the program listens. Without Docker, `:8080` is open to your whole network |
| `MUSHOP_OPS_LISTEN` | `localhost:8081`, in the image `:8081` | where `/healthz`, `/readyz` and `/metrics` are |

## When a part does not answer

The rest of the shop goes on. Every call that needs that part answers with a sentence that names it, like
"The cart does not answer. Try again in a moment.", and the pages show it. The start page says which part
it is.

| Away | What does not work |
|---|---|
| catalogue | products and pictures, a look into the cart, ordering, the helper, everything for assistants |
| cart | the cart, ordering, the lists of the helper and of assistants |
| customer | registering, signing in, address and card, ordering, and a look at earlier orders |
| order | ordering, and a look at earlier orders |
| the web server with the pages | only the pages. The start page with the helper, the assistants and their links still work |

## What it does not do

- It takes no money and sends no goods and no mail. An order counts as shipped after ten seconds. A card
  whose number ends in 0002 is refused, so that you can see that too.
- The number in stock stays the same, whatever people order.
- The sample parts live in memory. A restart empties them, and only one copy of the program can run.
  With all four parts as services and `MUSHOP_SECRET` set, there can be several.
- They keep a cart, an account or an order for three days after somebody used it last, and at most 5,000
  of each. Then the one that nobody has used for the longest time goes.
- It knows only its four parts. A service for something else, like reviews, gets a path of its own at
  the gateway in front of the shop.
- There are no pages for the people who run a shop.

## Work on it

```sh
go test ./...
node --test internal/page/talk_test.mjs
```

The program needs Go 1.27 and nothing else: it has no dependencies. Only the second line needs Node,
22.7 or later: it tests how the start page shows the answer of an agent.

| Folder | |
|---|---|
| [internal/shop](internal/shop) | the rules of the shop, and the four parts as interfaces |
| [internal/sample](internal/sample) | the parts with sample data |
| [internal/service](internal/service) | the parts as services, both sides |
| [internal/storefront](internal/storefront) | the calls that the pages of the storefront make |
| [internal/ucp](internal/ucp) | the way in for assistants |
| [internal/helper](internal/helper) | the helper |
| [internal/page](internal/page) | the start page and the page behind an assistant's link |
| [api](api) | both contracts as OpenAPI files |

## License

Apache License 2.0, see [LICENSE](LICENSE).
