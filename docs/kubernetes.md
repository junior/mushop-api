# In a Kubernetes cluster

Four folders in [deploy/kubernetes](../deploy/kubernetes), each for `kubectl apply -k`:

| Folder | What it is |
|---|---|
| `base` | the shop and its pages, with sample data |
| `gateway` | a public address, if your cluster has a Gateway |
| `split` | `base` with catalogue, cart, customer and order as services |
| `agents` | which tools AI assistants may use |

Everything goes into the namespace `mushop`. It has the level `restricted`: the cluster itself refuses a
pod that runs as root or asks for special rights.

## The shop in a new cluster

[kind](https://kind.sigs.k8s.io) makes a cluster inside a container. The images are not published yet,
so the first command builds both, under the names that the files use.

```sh
docker compose build
kind create cluster --name mushop
kind load docker-image --name mushop \
  ghcr.io/junior/mushop-api:0.1.0 ghcr.io/junior/mushop-storefront:3.2.0
kubectl apply -k deploy/kubernetes/base
kubectl -n mushop wait --for=condition=Available deployment --all
kubectl -n mushop port-forward service/mushop-api 8080:80
```

Open http://localhost:8080. The last command stays with one pod. When that pod is replaced, start the
command again. `kind delete cluster --name mushop` removes the cluster again.

After a `git pull` or a change to the program, build and load the images again, and apply the files
again. The image of the API keeps its name, so the cluster does not see that it is a new one. This
starts it: `kubectl -n mushop rollout restart deployment`.

The Service `mushop-api` is the only way in that you need: the shop passes on what belongs to the pages.
The program has its health and its metrics on port 8081, and the pages have their numbers on port 8888.
No Service leads to these two.

If a storefront older than 3.0.0 runs in your cluster, delete it before you apply the files, because old
and new pages cannot answer at the same time: `kubectl -n mushop delete deployment mushop-storefront`.

## What a restart loses

Carts, customers and orders are in the memory of the program. They are gone when its pod starts again,
also after an update or when a node goes away, and everybody is signed out. Two copies would be two
different shops. So `base` has one copy, and there is a short break when a new one comes.

## A public address

`gateway` is an HTTPRoute. Your cluster needs the Gateway API and a Gateway that takes routes from this
namespace. Write its name into [route.yaml](../deploy/kubernetes/gateway/route.yaml), and your address
there and into [address.yaml](../deploy/kubernetes/gateway/address.yaml). The program reads its address
when it starts, and so it has to start again:

```sh
kubectl apply -k deploy/kubernetes/gateway
kubectl -n mushop rollout restart deployment/mushop-api
```

If your cluster has another way in, send everything to the Service `mushop-api`. Of this folder you need
only the address, `kubectl -n mushop apply -f deploy/kubernetes/gateway/address.yaml`, and the restart.

## The parts as services

```sh
kubectl -n mushop create secret generic mushop-secret \
  --from-literal=MUSHOP_SECRET="$(openssl rand -hex 32)"
kubectl apply -k deploy/kubernetes/split
```

The shop sells toys now, because its catalogue is a service with
[other products](../examples/catalogue). Take it away, and http://localhost:8080/api/ shows which part
is missing, while the rest of the shop goes on:

```sh
kubectl -n mushop scale deployment/mushop-catalogue --replicas=0
```

Apply the folder again to bring it back.

- The shop itself runs twice. Both copies sign the cookies with the same secret, so it does not matter
  which one answers a visitor. But each counts its limits for itself: two copies allow twice as many
  questions to your agent. And each remembers only its own answers: an assistant that repeats a call can
  get a second list from the other copy.
- The catalogue runs twice as well. Cart, customer and order run once, because these samples have
  everything in their memory. What such a part knows is gone when it starts again.
- Only the shop may call the parts. This is a NetworkPolicy, and the network plugin of your cluster has
  to enforce it. The one in kind does.
- To use a service of your own, write its address into
  [shop.yaml](../deploy/kubernetes/split/shop.yaml) and take the example out of
  [parts.yaml](../deploy/kubernetes/split/parts.yaml). [services.md](services.md) says what it has to
  answer.

## Which tools an assistant may use

`agents` is one more HTTPRoute, on top of `gateway`. With it, assistants get the tools to look at
products, but not those to put a purchase together. Write the same Gateway and address into its
[route.yaml](../deploy/kubernetes/agents/route.yaml) first. A route for another address changes nothing,
and nobody tells you.

```sh
kubectl apply -k deploy/kubernetes/agents
```

It needs nothing but the Gateway API. An assistant that speaks MCP 2026-07-28 names the method and the
tool in the headers of each call, and the shop refuses a call whose headers and body differ.

- Assistants that speak only an older MCP cannot use this address. The way over plain HTTP is closed for
  all of them, although `/.well-known/ucp` still names it.
- `tools/list` still names all tools. The shop does not know what the gateway lets through.
- Whoever reaches the Service in another way can use all tools.
- A call that is not allowed ends with status 500, because a route has no better way to say no.

With or without this route, only a person can order: no assistant has a tool for it.

## What was tried

With kind 0.33 and Kubernetes 1.37, on one node and on three: `base`, `split` and the way from one to the
other and back, a purchase, a missing part, restarts of the shop and the catalogue, and a node that was
drained while calls went on. The network policy was enforced in both directions.

Not tried: a real gateway. The API server accepted both routes, with the Gateway API 1.7.1, and their
rules did what this page says in a small stand-in for a gateway.
