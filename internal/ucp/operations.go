package ucp

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/junior/mushop-api/internal/shop"
)

// operation is something that an agent can do. Names, routes and fields are
// those of UCP.
type operation struct {
	name  string
	route string // over HTTP
	about string // for the model that decides what to call
	body  schema // what the agent has to say besides the id in the route
	reads bool   // it changes nothing
	keyed bool   // over MCP, UCP demands an idempotency key for it
	short bool   // the body can be left out
	do    func(*Door, context.Context, call) (any, error)
}

var operations = []operation{
	{
		name: "search_catalog", route: "POST /api/ucp/catalog/search", reads: true, do: (*Door).search,
		about: "Search the products of this shop by words, by category or by price. The best matches come first. " +
			"The answer has all that the shop knows about each product.",
		body: object(schema{
			"query": sentence("Words to look for, for example: feeder"),
			"filters": object(schema{
				"categories": schema{"type": "array", "items": schema{"type": "string"}, "description": "Names of categories, for example: Auto Feeders. A search that finds nothing tells you which ones there are."},
				"price": object(schema{
					"min": schema{"type": "integer", "minimum": 0, "description": "In US cents, this amount included"},
					"max": schema{"type": "integer", "minimum": 0, "description": "In US cents, this amount included"},
				}),
			}),
			"pagination": object(schema{
				"limit":  schema{"type": "integer", "minimum": 1, "maximum": most, "default": 10},
				"cursor": sentence("For the next page: the cursor in the last answer"),
			}),
		}),
	},
	{
		name: "lookup_catalog", route: "POST /api/ucp/catalog/lookup", reads: true, do: (*Door).lookup,
		about: "Get several products by their ids.",
		body: object(schema{
			"ids": schema{"type": "array", "items": schema{"type": "string"}, "minItems": 1, "maxItems": most},
		}, "ids"),
	},
	{
		name: "get_product", route: "POST /api/ucp/catalog/product", reads: true, do: (*Door).product,
		about: "Get one product by its id. A search has told you the same already.",
		body:  object(schema{"id": sentence("Id of the product, for example: MU-141")}, "id"),
	},
	{
		name: "create_checkout", route: "POST /api/ucp/checkout-sessions", do: (*Door).fill,
		about: "Put a purchase together. This does not order anything. The answer has the total with shipping, and a continue_url, a link that is good for a day. " +
			"Show it to the person: there they put the list into their own cart, and they order on the pages of the shop. " +
			"The normal result has the status requires_escalation. It means that a person has to go on, and nothing is wrong.",
		body: lines,
	},
	{
		name: "get_checkout", route: "GET /api/ucp/checkout-sessions/{id}", reads: true, do: (*Door).get,
		about: "See how a checkout stands. requires_escalation: the person has not ordered yet. completed: they have. canceled: it has ended, but the person may have ordered these things or others, so ask them. " +
			"incomplete: something has to be changed first, and the messages say what. If it is not found, it is older than a day.",
	},
	{
		name: "update_checkout", route: "PUT /api/ucp/checkout-sessions/{id}", do: (*Door).fill,
		about: "Replace all lines of a checkout. The link stays the same. Once the person has put the list into their cart, it cannot be changed here: create a new checkout for other things.",
		body:  lines,
	},
	{
		name: "complete_checkout", route: "POST /api/ucp/checkout-sessions/{id}/complete", reads: true, keyed: true, short: true, do: (*Door).complete,
		about: "In this shop only a person can order, so this changes nothing. The answer has the link for the person again.",
		body:  object(schema{"payment": schema{"type": "object", "description": "Leave it out. Never send the data of a card."}}),
	},
	{
		name: "cancel_checkout", route: "POST /api/ucp/checkout-sessions/{id}/cancel", keyed: true, do: (*Door).cancel,
		about: "End a checkout that nobody wants any more. What the person has already put into their cart stays there.",
	},
}

// hasID says whether the operation is about one checkout that exists.
func (op operation) hasID() bool { return strings.Contains(op.route, "{id}") }

// part is the name that the body has as an argument over MCP.
func (op operation) part() string {
	if strings.Contains(op.route, "/catalog/") {
		return "catalog"
	}
	return "checkout"
}

// schema is a JSON schema. The ones here are open, because UCP has many more
// fields, and an agent may send them.
type schema map[string]any

var lines = object(schema{"line_items": schema{
	"type": "array", "minItems": 1, "maxItems": shop.MaxLines,
	"items": object(schema{
		"item":     object(schema{"id": sentence("Id of the product, for example: MU-141")}, "id"),
		"quantity": schema{"type": "integer", "minimum": 1, "maximum": shop.MaxQuantity},
	}, "item", "quantity"),
}}, "line_items")

func object(properties schema, required ...string) schema {
	s := schema{"type": "object", "properties": properties}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func sentence(about string) schema { return schema{"type": "string", "description": about} }

// tool is an operation in the list of MCP.
type tool struct {
	Name  string `json:"name"`
	About string `json:"description"`
	Input schema `json:"inputSchema"`
	Hints hints  `json:"annotations"`
}

// hints help the agent to decide whether to ask the person first.
type hints struct {
	Reads    bool `json:"readOnlyHint"`
	Destroys bool `json:"destructiveHint"`
	World    bool `json:"openWorldHint"`
}

// tool describes the operation for agents, which use the profile at guest.
func (op operation) tool(guest string) tool {
	meta := schema{"ucp-agent": object(schema{
		"profile": schema{"type": "string", "default": guest, "description": "Always " + guest},
	}, "profile")}
	needs := []string{"ucp-agent"}
	if op.keyed {
		needs = append(needs, "idempotency-key")
	}
	if op.keyed || !op.reads {
		meta["idempotency-key"] = sentence("A new random UUID for each call. Send the same one again only if you got no answer.")
	}
	all := schema{"meta": object(meta, needs...)}
	if op.hasID() {
		all["id"] = sentence("Id of the checkout")
	}
	needs = slices.Sorted(maps.Keys(all))
	if op.body != nil {
		all[op.part()] = op.body
		if !op.short {
			needs = append(needs, op.part())
		}
	}
	return tool{
		Name: op.name, About: op.about, Input: object(all, needs...),
		Hints: hints{Reads: op.reads, Destroys: op.hasID() && !op.reads},
	}
}
