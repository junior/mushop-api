# A service of your own

The shop has four parts: the catalogue, the carts, the customers and the orders. The program has a
sample of each. Any of them can be a service instead, in any language: a program that takes a few HTTP
calls and answers with JSON. The rules stay in the shop: what a cart costs, how much it holds, who may
see an order.

[mushop-catalogue](https://github.com/junior/mushop-catalogue) is such a service: a catalogue in
PostgreSQL, with the same products to begin with.

## Switch a part over

```sh
MUSHOP_CATALOGUE=http://localhost:9000 go run .
```

That is the shop without its pages. With them, it runs in a container, and there your machine is not
`localhost`:

```sh
MUSHOP_CATALOGUE=http://host.docker.internal:9000 docker compose up
```

On Linux, your service then has to listen on `0.0.0.0`, because containers do not reach `127.0.0.1`.

The other three are `MUSHOP_CART`, `MUSHOP_CUSTOMER` and `MUSHOP_ORDER`. The start page,
http://localhost:8080/api/, says which parts are services and whether they answer within a second. For
that it asks for things that nobody has: the cart `p_status`, the customer `c_status` and the order
`status`. The catalogue gets a `GET /lookup` without an `id`.
[compose.split.yaml](../compose.split.yaml) runs all four as containers.

For other products alone you need no service: `MUSHOP_PRODUCTS` takes a folder like
[examples/catalogue](../examples/catalogue). Its `products.json` is a list of `Product` from
[the OpenAPI file](../api/services.openapi.json), and the pictures are in `images`. The storefront knows
the categories in this example and shows them in four departments. All others are under "More".

If a service keeps the carts, the customers or the orders, set `MUSHOP_SECRET` too, to at least 32
characters. Without it, people do not find them again after a restart of the shop.

The program can also play a part itself. Ask it when you want to know how your service should answer:

```sh
MUSHOP_SERVE=cart MUSHOP_LISTEN=localhost:9001 MUSHOP_OPS_LISTEN=localhost:9002 go run .
```

And in a second terminal:

```sh
curl -i http://localhost:9001/carts/p_1
```

## The calls

[api/services.openapi.json](../api/services.openapi.json) has the exact form of all questions and
answers.

| Part | Call | Answer | Refusal |
|---|---|---|---|
| catalogue | `GET /products?q=&category=&min=&max=&limit=&cursor=` | 200, products that match all of it | |
| | `GET /lookup?id=&id=` | 200, those that exist. Without an `id`, an empty list | |
| | `GET /images/{name}` | 200, the picture | 404 `not-found` |
| cart | `GET /carts/{id}` | 200, the cart | |
| | `PUT /carts/{id}` | 200, the cart with a new version | 409 `changed` |
| customer | `POST /customers` | 201, the new customer | 409 `name-taken` |
| | `POST /sign-in` | 200, the customer | 401 `wrong-login` |
| | `GET /customers/{id}` | 200, the customer | 404 `not-found` |
| | `PUT` or `DELETE /customers/{id}/address` | 200, the customer after it | 404 `not-found` |
| | `PUT` or `DELETE /customers/{id}/card` | 200, the customer after it | 404 `not-found` |
| order | `POST /orders` | 201, the order | 402 `card-refused`, 409 `cart-closed` or `sold-out` |
| | `GET /orders/{id}` | 200, the order | 404 `not-found` |
| | `GET /orders?customer=` | 200, their orders, the newest first | |

A search and a call that stores something can end with 400 `invalid`, because something in it is wrong.
Every call can end with 503 `unavailable`, because the service has a problem of its own.

## The rules

**A refusal has a `kind` and a `message`.** The shop goes by the kind, and the visitor reads the
message:

```json
{"kind": "card-refused", "message": "This card was refused. Try another one."}
```

Anything else counts as no answer: a 404 without a kind, a kind that the table does not have for this
call, a web page, a price like 7.50 instead of whole cents, another cart than the one that the shop asked
for. The visitor then reads "The cart does not answer. Try again in a moment.", and the log of the shop
says what was wrong.

**A cart gets a new version whenever it is saved.** One that was never saved is no error, but
`{"id": "p_1", "lines": []}` without a version. `PUT` brings the whole cart with the version that the
shop has read, so the first time without one. If that is not the newest version, answer `changed`: the
shop reads the cart again and repeats what it wanted to do. Otherwise store all fields as they came,
and make up a version that no cart has had before. Compare and store in one step, or one of two
changes at the same moment is lost.

**A cart need not be kept forever.** One with `until` can go after that time. The shop looks at it too.
How long to keep any other is up to you. The sample keeps it for three days after its last use.

**A cart becomes one order.** The shop sends an order again when the answer got lost, maybe while the
service still works on the first one. Take the payment only once, and answer with the order that
exists. The same cart with other products or for another customer is `cart-closed`.

**The shop does not count the stock.** Before an order it asks the catalogue how many there are, and it
tells nobody that they are gone. That is between your services. If somebody else was faster, answer
`sold-out`, with the id of the product as `product`.

**Lists can come in pages.** With `limit`, answer with no more products than that. If there are more,
`next` is the `cursor` for the following page. Without `limit` the shop wants all products and asks
until there is no `next`, for at most 100 pages.

**Time and size have limits.** The shop waits 2 seconds, but 5 for customers and for placing an order.
A list has 2 seconds for all its pages together. JSON can have 4 MB, and a picture 8 MB and 30 seconds.
After a failed connection or a 502, 503 or 504 the shop asks once more, but not to save a cart and not
for customers. A `GET` can come one time more than that, if an open connection ends just then. A
redirect is no answer.

**Texts are not endless.** Names, a city and a country come with at most 64 characters, a street with 128,
an e-mail address with 254, a house number and a postcode with 16, and an expiry date with 7.

**Ids become parts of addresses.** They have up to 64 letters, digits, dots, `_` and `-`, and begin with
a letter or a digit. The id of a customer has no dot. The name of a picture has the same form, and ends
in `.svg`, `.png`, `.jpg`, `.jpeg`, `.webp` or `.avif`.

**Money is in whole cents,** also in `min` and `max`. Times look like `2026-12-24T18:30:00Z`. A list with
nothing in it is `[]`.

**A service believes the shop.** No call says which visitor it is for, because the shop has checked that.
So nobody else may reach your service. The header `X-Request-Id` is also in the log of the shop, so
write it into yours. But never write a body there: passwords are in it as they were typed.

## A complete catalogue

Save this as `catalogue.py`. It needs Python 3.9 or later and nothing else.

```python
import json
from socketserver import ThreadingMixIn
from urllib.parse import parse_qs
from wsgiref.simple_server import WSGIServer, make_server

PRODUCTS = [{"id": "fish-1", "brand": "", "title": "Felt fish", "description": "It does not smell.",
             "price": 750, "stock": 12, "categories": ["Toys"], "images": ["fish.svg"]},
            {"id": "fish-9", "brand": "", "title": "Shoal of felt fish", "description": "Nine of them.",
             "price": 4999, "stock": 0, "categories": ["Toys", "Gifts"], "images": ["fish.svg"]}]
PICTURES = {"/images/fish.svg": '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">'
                                '<path fill="teal" d="M1 5q3-4 6 0l2-2v4l-2-2q-3 4-6 0z"/></svg>'}

def search(q=[""], category=[], min=[0], max=[10**9], limit=[100], cursor=["0"], **others):
    words = q[0].lower().split()
    found = [p for p in PRODUCTS if int(min[0]) <= p["price"] <= int(max[0])
             and all(word in (p["title"] + " " + p["description"]).lower() for word in words)
             and (not category or set(category) & set(p["categories"]))]
    start = int(cursor[0]) if cursor[0].isdecimal() else 0
    end = start + int(limit[0])
    page = {"products": found[start:end], "total": len(found)}
    return page | {"next": str(end)} if end < len(found) else page

def catalogue(request, start):
    path, asked = request["PATH_INFO"], parse_qs(request["QUERY_STRING"])
    status, kind = "200 OK", "application/json"
    if path == "/products":
        answer = search(**asked)
    elif path == "/lookup":
        answer = {"products": [p for p in PRODUCTS if p["id"] in asked.get("id", [])]}
    elif path in PICTURES:
        answer, kind = PICTURES[path], "image/svg+xml"
    else:
        status, kind = "404 Not Found", "application/problem+json"
        answer = {"kind": "not-found", "message": "There is no such picture."}
    start(status, [("Content-Type", kind)])
    return [(answer if path in PICTURES else json.dumps(answer)).encode()]

class Server(ThreadingMixIn, WSGIServer): daemon_threads, request_queue_size = True, 128

make_server("127.0.0.1", 9000, catalogue, Server).serve_forever()
```

Every parameter is a list there, because `category` and `id` can come several times. Start it, and then
the shop with `MUSHOP_CATALOGUE` as above:

```sh
python3 catalogue.py
```

http://localhost:8080/api/catalogue shows the two products as the pages get them.
