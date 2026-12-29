# In a Kubernetes cluster

Five folders in [deploy/kubernetes](../deploy/kubernetes), each for `kubectl apply -k`:

| Folder | What it is |
|---|---|
| `base` | the shop and its pages, with sample data |
| `helper` | an AI agent behind the chat, with a language model of yours |
| `gateway` | a public address, if your cluster has a Gateway |
| `split` | `base` with catalogue, cart, customer and order as services |
| `agents` | which tools AI assistants may use |

If you like Helm better, [its chart](https://github.com/junior/mushop-helm) starts the same, and takes its settings
from one file.

Everything goes into the namespace `mushop`. It has the level `restricted`: the cluster itself refuses a
pod that runs as root or asks for special rights.

## The shop in a new cluster

Any cluster will do. [kind](https://kind.sigs.k8s.io) makes one inside a container: `kind create cluster`,
and `kind delete cluster` when you are done.

```sh
kubectl apply -k deploy/kubernetes/base
kubectl -n mushop wait --for=condition=Available deployment --all --timeout=5m
kubectl -n mushop port-forward service/mushop-api 8080:80
```

Open http://localhost:8080. The last command stays with one pod. When that pod is replaced, start the
command again. `kubectl delete namespace mushop` removes everything.

It also works without a checkout of this repository, for every folder that you do not have to edit first.
`kubectl` needs `git` for it:

```sh
kubectl apply -k "https://github.com/junior/mushop-api/deploy/kubernetes/base?ref=v0.2.0"
```

The Service `mushop-api` is the only way in that you need: the shop passes on what belongs to the pages.
The program has its health and its metrics on port 8081, and the pages have their numbers on port 8888.
No Service leads to these two.

If a storefront older than 3.0.0 runs in your cluster, delete it before you apply the files, because old
and new pages cannot answer at the same time: `kubectl -n mushop delete deployment mushop-storefront`.

## A newer version

Apply the same folders as before, with the newer files, or with the newer tag behind `ref=`. If you have
changed a file, like the address in `gateway`, make the same change in the newer one first.

If you use `split`, leave out `base`: `split` has it inside, and `base` alone gives the shop its own sample
data back.

## What a restart loses

Carts, customers and orders are in the memory of the program. They are gone when its pod starts again,
also after an update or when a node goes away, and everybody is signed out. Two copies would be two
different shops. So `base` has one copy, and there is a short break when a new one comes.

## Your own images

Build them and push them to your registry, as [the README](../README.md#make-your-own-images) says. Then
write this into a file `kustomization.yaml` in a folder of your own:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - https://github.com/junior/mushop-api/deploy/kubernetes/base?ref=v0.2.0
images:
  - {name: ghcr.io/junior/mushop-api, newName: docker.io/you/mushop-api, newTag: "1.0"}
  - {name: ghcr.io/junior/mushop-storefront, newName: docker.io/you/mushop-storefront, newTag: "1.0"}
```

`kubectl apply -k .` in that folder starts the shop with your images. With `split` in place of `base`, the
parts take them, too. Leave out the line of an image that you have not changed.

For the folder `helper`, add it under `resources`, and one line for both the agent and its door under `images`:
`- {name: ghcr.io/junior/mushop-agent, newName: docker.io/you/mushop-agent, newTag: "1.0"}`

In a cluster of kind you need no registry. Build without `--push` and load them:
`kind load docker-image docker.io/you/mushop-api:1.0 docker.io/you/mushop-storefront:1.0`
With `helper`, add `docker.io/you/mushop-agent:1.0`.

## A language model behind the chat

By itself, the chat follows a few rules. `helper` puts [the example agent](../examples/agent) in their
place. It takes any model that can use tools at an OpenAI-compatible `/chat/completions`. The cluster has to
reach it, so `localhost` does not work. Write yours into a file `model.env`, without quotation marks:

```sh
MODEL_URL=https://api.example.com/v1
MODEL_NAME=name-of-the-model
MODEL_KEY=your-key
```

Then:

```sh
kubectl -n mushop create secret generic mushop-model --from-env-file=model.env
kubectl -n mushop create configmap mushop-address --from-literal=url=http://localhost:8080
kubectl apply -k deploy/kubernetes/helper
kubectl -n mushop rollout restart deployment/mushop-api
```

The second one says where people open the shop, because the links that the agent gives them begin with it.
Leave it out if you have applied `gateway`, which says it, too.

Everybody who can open the shop can ask your model, and that can cost money. So set a spending limit where
you get it. At most 200 questions a day reach the agent. This makes it 50:
`kubectl -n mushop set env deployment/mushop-api MUSHOP_HELPER_RUNS=50`

Without the Secret, the agent has two rules in place of the model.

`mushop-door` is the way from the agent to your model. It has the key, and
[the agent has none](../examples/agent/README.md#no-key-for-the-agent). A NetworkPolicy lets the agent call the
shop and this door, and nothing else. The network plugin of your cluster has to enforce it, and not every one
does.

For another model or another key, change `model.env`, delete the Secret with
`kubectl -n mushop delete secret mushop-model`, make it again with the first command, and restart both:
`kubectl -n mushop rollout restart deployment/mushop-agent deployment/mushop-door`

If the chat gives no answer, see first whether all pods run: `kubectl -n mushop get pods`. If one cannot start,
`kubectl -n mushop describe pod` says why. If all run, or if one starts again and again, one of these two logs
says why. [The example](../examples/agent/README.md#no-key-for-the-agent) has the meaning of the numbers in them.

```sh
kubectl -n mushop logs deployment/mushop-door
kubectl -n mushop logs deployment/mushop-agent
```

If the agent says there that the shop does not answer, your cluster probably looks up names in a place that
the NetworkPolicy does not know. This shows it, behind `nameserver`:
`kubectl -n mushop exec deployment/mushop-storefront -- cat /etc/resolv.conf`. For 10.96.0.10, write
`- ipBlock: {cidr: 10.96.0.10/32}` under the line with `169.254.0.0/16` in
[network.yaml](../deploy/kubernetes/helper/network.yaml), and apply the folder again. In OpenShift, the rule has
to name the namespace `openshift-dns` and the port 5353 instead.

For an agent of your own, this takes the place of the first and the third of the four commands above:

```sh
kubectl -n mushop create configmap mushop-helper --from-literal=url=http://your-agent.your-namespace:8090
```

[helper.md](helper.md) says what such an agent has to do.

Or it takes the place of the example, and gets the door to your model, too. Write its image into
[agent.yaml](../deploy/kubernetes/helper/agent.yaml), and use all four commands. In a `kustomization.yaml` of
yours, this does the same, while `images:` would change the door as well:

```yaml
patches:
  - target: {kind: Deployment, name: mushop-agent}
    patch: |
      - {op: replace, path: /spec/template/spec/containers/0/image, value: docker.io/you/your-agent:1.0}
```

It has to listen on port 8090 and answer at `/`. It finds the shop in `MUSHOP_MCP`, the door in `MODEL_URL` and
the name of the model in `MODEL_NAME`, the only one that the door leads to. It cannot run as root or write to
its disk, and it has 128 MiB of memory. If it has to call something else, add a rule to `network.yaml`.

`kubectl delete -k deploy/kubernetes/helper` and a restart of the shop bring its own rules back. That is
also the first step from this folder to an agent somewhere else.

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

With or without this route, no tool of the shop can order.

## What was tried

With kind 0.33 and Kubernetes 1.37, on one node and on three: `base`, `split` and the way from one to the
other and back, a purchase, a missing part, restarts of the shop and the catalogue, and a node that was
drained while calls went on. Also `helper`, without a model and with a small stand-in for one, and images
of one's own. The network policies were enforced: from the place of the agent, only the shop and the door
could be reached.

Not tried: a real language model and a real gateway. The API server accepted both routes, with the Gateway
API 1.7.1, and their rules did what this page says in a small stand-in for a gateway.
