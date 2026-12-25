package helper

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// Picker is what the helper may do in the shop. There is no way in it to order,
// so the compiler keeps the rule that only a person can.
type Picker interface {
	Search(ctx context.Context, q shop.Query) (shop.Page, error)
	Lookup(ctx context.Context, ids []string) ([]shop.Product, error)
	FillAgentCart(ctx context.Context, id string, lines []shop.Line) (shop.PricedCart, error)
}

// few is how many products the helper names in one answer.
const few = 5

const about = `I am no AI, only a few rules. Say for example "find a brush under 15 dollars" or "how much is the fountain?", ` +
	`and then "I take the first one": that puts it on a list for you. You order it yourself.`

// Scripted is the helper that is built in. It is no AI and says so. It goes by
// single words, and by what it has said before in the same talk.
func Scripted(s Picker, address web.Address) web.Handler {
	lists := web.NewBudget(100, time.Second/20) // as many as assistants can make
	return func(w http.ResponseWriter, r *http.Request) error {
		t, _, err := read(r)
		if err != nil {
			return err
		}
		h := helper{shop: s, lists: lists}
		if at, known := address.Of(r); known {
			h.address = at
		}
		text, err := h.answer(r.Context(), t)
		if err != nil {
			return err
		}
		id := rand.Text()
		begin(w)
		for _, e := range slices.Concat(
			[]event{{"type": "RUN_STARTED", "threadId": t.Thread, "runId": t.Run, "protocolVersion": "1.0"}},
			h.search,
			[]event{
				{"type": "TEXT_MESSAGE_START", "messageId": id, "role": "assistant"},
				{"type": "TEXT_MESSAGE_CONTENT", "messageId": id, "delta": text},
				{"type": "TEXT_MESSAGE_END", "messageId": id},
				{"type": "RUN_FINISHED", "threadId": t.Thread, "runId": t.Run, "outcome": event{"type": "success"}},
			},
		) {
			if send(w, e) != nil {
				break // the visitor has left
			}
		}
		return nil
	}
}

// helper answers one question.
type helper struct {
	shop    Picker
	lists   *web.Budget
	address string  // of the shop, empty if no person can open it
	search  []event // what the helper has looked for, if it has
}

func (h *helper) answer(ctx context.Context, t talk) (string, error) {
	q := understand(t.question())
	price := "" // of something in the talk: "I take the one for $14.80"
	if q.most != nil && t.offered(0, q.most.Dollars()) != "" {
		price = q.most.Dollars()
	}
	if len(q.words) == 0 && q.place == 0 && !q.has(it) && t.offered(q.number, price) != "" {
		q.place, q.number = q.number, 0 // "I take 2" is the second one, "I take 2 of them" is not
	}
	earlier := cmp.Or(t.offered(q.place, price), t.offered(q.place, ""))
	switch {
	case q.has(other), len(q.words) == 0 && q.has(take) && q.has(look):
		return "I cannot help with that. " + about, nil

	case q.place > 0 && earlier != "", len(q.words) == 0 && (q.place > 0 || q.has(take|it)):
		products, err := h.shop.Lookup(ctx, []string{earlier})
		switch {
		case err != nil:
			return "", err
		case q.most != nil && q.place == 0 && (len(products) == 0 || !q.has(ask) && products[0].Price > *q.most):
			return h.offer(ctx, q) // "2 pieces under $10" after a list of feeders
		case len(products) == 0:
			return "I do not know which product you mean. First ask me for something, for example: find a brush under 15 dollars", nil
		case q.has(take), !q.has(ask): // "The second one, please" is enough, unless it is a question
			return h.list(ctx, products[0], q.number)
		}
		return describe(products[0]) + "\nIf you want it, say: I take it", nil

	case len(q.words) > 0, q.most != nil, q.has(look):
		return h.offer(ctx, q)

	case q.has(thanks):
		return "You are welcome.", nil
	}
	return "I am the shop's helper. " + about, nil
}

// offer says what there is. If it is only one, and the visitor wants to have
// it, it is on a list at once.
func (h *helper) offer(ctx context.Context, q question) (string, error) {
	products, err := h.find(ctx, q)
	if err != nil || len(products) == 0 {
		return "I found nothing for that. Try another simple English word, like brush, bowl, litter or food, or a higher price.", err
	}
	if q.has(take) && len(products) == 1 {
		return h.list(ctx, products[0], q.number)
	}
	lines := []string{"I found this:"}
	if len(products) > few {
		products, lines[0] = products[:few], "I found more than I can show here. Some of it:"
	}
	for i, p := range products {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, describe(p)))
	}
	return strings.Join(append(lines, "If you want one, say for example: I take the first one"), "\n"), nil
}

// find looks for products. For the search of the shop, one word of many is
// enough. The helper wants half of them, and it wants them in a name. Only if no
// name has them, it goes by everything that is written about a product, where
// the beginning of a word is enough: "feed" finds a feeder.
func (h *helper) find(ctx context.Context, q question) ([]shop.Product, error) {
	words := strings.Join(q.words, " ")
	page, err := h.shop.Search(ctx, shop.Query{Words: words, Max: q.most, Limit: 50})
	if err != nil {
		return nil, err
	}
	var found, second []shop.Product
	for _, p := range page.Products {
		name := p.ID + " " + p.Title + " " + strings.Join(p.Categories, " ")
		if q.fits(name, func(have, want string) bool { return stem(have) == want }) {
			found = append(found, p)
		} else if q.fits(strings.Join([]string{name, p.Brand, p.Description, p.Size, p.Colors}, " "), strings.HasPrefix) {
			second = append(second, p)
		}
	}
	if found == nil {
		found = second
	}
	h.search = call(words, q.most, found[:min(few, len(found))])
	return found, nil
}

// call shows a search as the call of a tool, like the ones that an agent makes.
func call(words string, most *shop.Cents, found []shop.Product) []event {
	query, products := event{"query": words}, []event{}
	if most != nil {
		query["max_price"] = float64(*most) / 100
	}
	for _, p := range found {
		products = append(products, event{"id": p.ID, "title": p.Title, "price": float64(p.Price) / 100, "in_stock": p.Stock > 0})
	}
	arguments, _ := json.Marshal(query, json.Deterministic(true))
	result, _ := json.Marshal(event{"products": products}, json.Deterministic(true))
	id := rand.Text()
	return []event{
		{"type": "TOOL_CALL_START", "toolCallId": id, "toolCallName": "search_products"},
		{"type": "TOOL_CALL_ARGS", "toolCallId": id, "delta": string(arguments)},
		{"type": "TOOL_CALL_END", "toolCallId": id},
		{"type": "TOOL_CALL_RESULT", "messageId": rand.Text(), "toolCallId": id, "role": "tool", "content": string(result)},
	}
}

// list puts a product on a list, as an agent does, and answers with the link.
func (h *helper) list(ctx context.Context, p shop.Product, number int) (string, error) {
	number, only := min(max(number, 1), shop.MaxQuantity), ""
	switch {
	case h.address == "":
		return "This shop does not know its own address, so I cannot make a link for you. Whoever runs it has to set MUSHOP_PUBLIC_URL.", nil
	case p.Stock == 0:
		return p.Title + " is sold out. Ask me for something else.", nil
	case !h.lists.Take():
		return "I have made too many lists. Ask me again in a few seconds.", nil
	}
	if p.Stock < number {
		number, only = p.Stock, fmt.Sprintf("There are only %d in stock. ", p.Stock)
	}
	b, err := h.shop.FillAgentCart(ctx, "", []shop.Line{{Product: p.ID, Quantity: number}})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%sI made a list for you with %d x %s, %s with shipping. Nothing is ordered yet. You can put it into your cart here: %s/api/checkout/%s",
		only, number, p.Title, b.Sums.Total.Dollars(), h.address, b.ID), nil
}

// describe writes down a product. The id at the end is for offered.
func describe(p shop.Product) string {
	stock := fmt.Sprintf("%d in stock", p.Stock)
	if p.Stock == 0 {
		stock = "sold out"
	}
	return fmt.Sprintf("%s, %s, %s (%s)", p.Title, p.Price.Dollars(), stock, p.ID)
}

var described = regexp.MustCompile(`(?m)^(?:(\d)\. )?.+, \$.+ \(([A-Za-z0-9._-]+)\)$`)

// offered returns the id of the product that the helper has named last, with this
// number and this price. 0 and "" stand for any: of a list, the first one.
func (t talk) offered(number int, price string) string {
	for _, m := range slices.Backward(t.Messages) {
		if m.Role != "assistant" {
			continue
		}
		for _, line := range described.FindAllStringSubmatch(m.text(), -1) {
			if (number == 0 || line[1] == strconv.Itoa(number)) && strings.Contains(line[0], price) {
				return line[2]
			}
		}
	}
	return ""
}

// question returns what the visitor has written last.
func (t talk) question() string {
	for _, m := range slices.Backward(t.Messages) {
		if m.Role == "user" {
			return m.text()
		}
	}
	return ""
}
