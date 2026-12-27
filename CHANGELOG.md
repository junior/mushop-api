# Changelog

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
