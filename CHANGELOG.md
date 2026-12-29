# Changelog

## 0.2.0

New: a door to your language model. An agent reads what strangers write, so it is better off without your key
and without a way to the internet. That is why the program of the example agent runs a second time, as the door.
The door has the key, and it sends the questions of the agent to your one model and nowhere else. This is so
with Docker Compose and in Kubernetes, where the network plugin of your cluster has to enforce the rules.
`examples/agent/README.md` says more. An agent of your own can use the door, too.

You start it as before, with the same three settings of the model or without a model. In a cluster, a change to
the Secret now needs a restart of `mushop-door`, too.

To update with Docker Compose, get the new files and use the same command as before. For a cluster, see
"A newer version" in `docs/kubernetes.md`. If you use images of your own, build them again first, also that of
the agent, because an older one cannot be the door. "Make your own images" in the README has the command. The
sample parts live in memory. So their carts, new customers and orders are gone afterwards.

If you have changed the files for your model:

- What you have added to the agent for it, like a certificate, belongs to the door now: to the service `door` in
  `compose.yaml`, or to `deploy/kubernetes/helper/door.yaml`.
- If the model is a service in your `compose.yaml`, too, put it into the network `model`.

If you have put your own agent in the place of the example:

- It gets no key, and in its container `MODEL_URL` is now the address of the door. This one leads only to the
  model in `MODEL_NAME`. Your own three settings stay as they are, because the door gets them.
- It reaches only the shop and the door. If it needs more, add the network `default` to the service `agent` in
  `compose.yaml`, or a rule to `deploy/kubernetes/helper/network.yaml`.
- `images:` in a `kustomization.yaml` would now give your image to the door, too. "A language model behind the
  chat" in `docs/kubernetes.md` has a patch for the agent alone.

If your cluster looks up names in an unusual place, the agent needs a rule for that now. "A language model
behind the chat" in `docs/kubernetes.md` says how you notice, and what to do.

Also new:

- The images say which version they are, in the label `org.opencontainers.image.version`.
- A `MODEL_URL` that does not begin with `http://` or `https://` is refused at the start, for example one with a
  quotation mark.
- The door follows no redirect. If your model has moved, write its new address into `MODEL_URL`.

## 0.1.1

The shop starts with the storefront 3.2.2: products without a brand no longer make an empty line in the
filter. The sample products all have a brand, so you need this version only with a catalogue of your own.
The programs are the same as in 0.1.0.

To update with Docker Compose, get the new files and use the same command as before. For a cluster, see
"A newer version" in `docs/kubernetes.md`. The sample parts live in memory. So their carts, new customers
and orders are gone afterwards.

## 0.1.0

The first version.

- A whole demo shop with sample data behind the MuShop storefront 3.2.1: 30 products with drawings,
  carts, sign-in, a ready-made sample customer, and orders.
- Catalogue, cart, customer and order can each be a service instead. The program can also play each of
  them itself.
- AI assistants can shop over the Model Context Protocol (MCP) and over plain HTTP. They follow the
  Universal Commerce Protocol (UCP), release 2026-08-25. They fill a list, and a person orders it.
- The shop has a small helper, in a chat on its pages. An agent that speaks AG-UI can take its place.
- A start page shows what is running.
- Images for amd64 and arm64: the shop, and an example of an agent that answers in the chat with a language
  model of yours.
- Files for Docker Compose and Kubernetes: the shop, an agent behind the chat, the parts as services, a
  public address, and which tools assistants may use.

If you have built the shop yourself before this version, your image has the same name as the published
one. Run `docker compose pull` once to get that. A cluster of kind has to be made anew.
