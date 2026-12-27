# For AI assistants

An assistant can shop here for a person. It can look for products, put a purchase together, and see
later whether the person has ordered. It cannot order, sign in or see anything about a customer.

The shop follows the [Universal Commerce Protocol](https://ucp.dev) (UCP), release 2026-08-25. An
assistant can call it in two ways:

| | Address |
|---|---|
| The Model Context Protocol (MCP) | `http://localhost:8080/api/ucp/mcp` |
| Plain HTTP | `http://localhost:8080/api/ucp` |

Both do the same. The shop describes itself at `/.well-known/ucp`.

## Connect an assistant

Most assistants that can use MCP take a few lines like these. They need no key and no account.

```json
{
  "mcpServers": {
    "mushop": { "type": "http", "url": "http://localhost:8080/api/ucp/mcp" }
  }
}
```

Then ask for something: "Find a feeder for my cat for less than 70 dollars and prepare the order."
The assistant answers with a link. Open it, look at the list, and put it into your cart. You order on
the pages of the shop, like always.

An assistant that runs somewhere else cannot reach `localhost`. Give the shop a public address, and
write it into `MUSHOP_PUBLIC_URL`. The links for people are made from it.

## Call it yourself

Every call names a profile of the agent. This shop has one that everybody can use.

```sh
SHOP=http://localhost:8080
curl -s "$SHOP/api/ucp/catalog/search" \
  -H "UCP-Agent: profile=\"$SHOP/api/ucp/guest-profile.json\"" \
  -d '{"query": "feeder", "filters": {"price": {"max": 7000}}}'
```

And over MCP, the same search, and then a list for a person, with one feeder:

```sh
use() {
  curl -s "$SHOP/api/ucp/mcp" \
    -H 'MCP-Protocol-Version: 2025-11-25' \
    -d '{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
          "name": "'"$1"'",
          "arguments": {
            "meta": {"ucp-agent": {"profile": "'"$SHOP"'/api/ucp/guest-profile.json"}},
            '"$2"'}}}'
}
use search_catalog '"catalog": {"query": "feeder", "filters": {"price": {"max": 7000}}}'
use create_checkout '"checkout": {"line_items": [{"item": {"id": "MU-141"}, "quantity": 1}]}'
```

The link for the person is the `continue_url` in the answer. All amounts are in cents.

## What it can do

| MCP tool | HTTP, below `/api/ucp` | |
|---|---|---|
| `search_catalog` | `POST /catalog/search` | by words, category or price |
| `lookup_catalog` | `POST /catalog/lookup` | up to 50 products by id |
| `get_product` | `POST /catalog/product` | one product |
| `create_checkout` | `POST /checkout-sessions` | a new list for the person |
| `get_checkout` | `GET /checkout-sessions/{id}` | how it stands |
| `update_checkout` | `PUT /checkout-sessions/{id}` | replaces all lines |
| `complete_checkout` | `POST /checkout-sessions/{id}/complete` | changes nothing, see below |
| `cancel_checkout` | `POST /checkout-sessions/{id}/cancel` | ends it |

A checkout is a list that waits for a person:

| `status` | What it means |
|---|---|
| `requires_escalation` | A person has to go on. `continue_url` is the link for them. |
| `incomplete` | There is not enough of something. The messages say which line, and the assistant can change it. |
| `completed` | The person has ordered. The answer has the number of the order. |
| `canceled` | It has ended. The person may have ordered these things or others. |

Each of these answers also carries a warning for the person: this is a demo shop, so nothing is charged
and nothing is shipped.

A checkout ends a day after its last change. When the person has taken the things into their own cart,
the assistant can no longer change them. If the person then orders something else instead, the
checkout becomes `canceled`, and the assistant learns nothing about the other order. But if they have
signed out before, or order in another browser, it stays as it was.

An assistant that is not sure whether a call arrived can send it again with the same idempotency key.
It gets the same answer, and nothing happens twice. The key is a new random UUID for each call, in the
header `Idempotency-Key`, or over MCP in `meta` as `idempotency-key`. There, `complete_checkout` and
`cancel_checkout` must have one.

## Where the shop differs from UCP

- `complete_checkout` never places an order. It answers `agent_cannot_order` and gives the link again.
- The shop fetches no profiles. It knows only its own guest profile, so it does not know who calls.
- It offers no carts, no discounts, no choice of delivery and no messages about orders.
- Filters count in a search only. A lookup by ids gives all of these products.
- It keeps nothing that an assistant sends about a person.
- With `http://localhost` the links are not `https`.
- Idempotency keys are forgotten after a restart, and each copy of the shop knows only its own.
- MCP asks new programs not to use the error numbers -32000 to -32019, but UCP asks for two of them, so
  the shop uses them.
- UCP wants an error to have a fitting HTTP status over MCP as well. That is so for MCP 2026-07-28.
  For the older versions the status is 200, because a common Python client ends its whole connection
  at any other one.

The shop speaks MCP 2026-07-28, 2025-11-25 and 2025-06-18. It has been tried with the official clients
for Python (1.12, 1.30 and 2.4) and TypeScript (1.32 and 2.6).

## Rules that keep it safe

- The part of the program that talks to assistants gets an interface without a way to order. This is
  checked when the program is built, not when it runs.
- That holds for the tools of the shop. An assistant that can also use a browser or a shell can do there
  what a person can, because the shop cannot tell the two apart.
- All assistants together can make 20 changes a second, and 100 at once.
- A web page of somebody else cannot call the shop through the browser of a visitor.
