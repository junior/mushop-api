package helper

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"maps"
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
	AgentCart(ctx context.Context, id string) (shop.PricedCart, error)
	FillAgentCart(ctx context.Context, id string, lines []shop.Line) (shop.PricedCart, error)
}

// few is how many products the helper names in one answer.
const few = 5

const about = `I am no AI, only a few rules. Say for example "find a brush under 15 dollars" or "how much is the fountain?", ` +
	`and then "I take the first one": that puts it on a list for you, and "remove it" takes it off again. You order it yourself.`

// Scripted is the helper that is built in. It is no AI and says so. It goes by
// single words, and by what it has said before in the same talk.
func Scripted(s Picker, address web.Address) web.Handler {
	lists := web.NewBudget(100, time.Second/20) // as many as assistants can make
	return func(w http.ResponseWriter, r *http.Request) error {
		t, _, err := read(r)
		if err != nil {
			return err
		}
		h := helper{shop: s, lists: lists, talk: t, made: t.list()}
		if at, known := address.Of(r); known {
			h.address = at
		}
		text, err := h.answer(r.Context())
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
	talk    talk
	address string  // of the shop, empty if no person can open it
	made    string  // the list of this talk, if it has one
	search  []event // what the helper has looked for, if it has
}

func (h *helper) answer(ctx context.Context) (string, error) {
	t := h.talk
	q := understand(t.question(0))
	onList, listed := "", checkout.MatchString(t.last()) // the last answer was about the list
	var gone []shop.Line                                 // of a list that is in the cart already
	if listed {
		b, err := h.shop.AgentCart(ctx, h.made)
		if listed = err == nil && len(b.Lines) > 0 && b.State != shop.Canceled; listed {
			onList = b.Lines[len(b.Lines)-1].Product
			if b.State != shop.Open {
				gone = b.Lines
			}
		}
	}
	price := "" // of something in the talk: "I take the one for $14.80"
	if q.most != nil && t.offered(0, q.most.Dollars()) != "" {
		price = q.most.Dollars()
	}
	if len(q.words) == 0 && q.place == 0 && !q.has(it|them|some|more) && !listed && pick(t.last(), q.number, price) != "" {
		q.place, q.number = q.number, 0 // "I take 2" is the second one, but "I take 2 of them" is not, and right after a list it says how many
	}
	meant := cmp.Or(t.offered(q.place, price), t.offered(q.place, ""))
	if q.place == 0 && price == "" && listed {
		meant = onList // "put it into my cart", and it is on the list already
	}
	if len(understand(t.question(1)).also) > 0 && q.place == 0 {
		meant, listed = "", false // "remove it", right after "I take both"
	}
	if meant != "" && q.place > 0 && len(q.words) > 0 && !q.has(undo) {
		found, how, err := h.find(ctx, q)
		if err != nil {
			return "", err
		}
		if how == inFull && !slices.ContainsFunc(found, func(p shop.Product) bool { return p.ID == meant }) {
			switch {
			case q.several:
				return "One after the other, please. Say for example: I take the first one", nil // "and a comb"
			case !q.has(some):
				q.place, q.also, meant = 0, nil, "" // "I need a second bowl", "the Second Chance Floor Spray"
			}
		}
	}
	// Whether this is about something in the talk. "3 please" is, but not if it could be about one of several brushes.
	shown := t.shown()
	one := price != "" || listed || len(described.FindAllString(shown, 2)) < 2
	earlier := meant != "" && q.place > 0 || len(q.words) == 0 && (q.place > 0 || q.has(take|it|them|some) || q.number > 0 && one && !q.has(look))
	if !earlier && meant != "" && q.has(ask|take) && q.has(it|them) {
		found, how, err := h.find(ctx, q)
		if err != nil {
			return "", err
		}
		// "Is it quiet?", "I take it for my sister", but not "buy MU-302, 2 of them" and not
		// "is it a brush?": what a thing is stands at the end of its name.
		earlier = how < mostly || !q.has(take) && !slices.ContainsFunc(found, func(p shop.Product) bool {
			kind := p.Title[strings.LastIndex(p.Title, " ")+1:]
			return q.share(kind+" "+strings.Join(p.Categories, " "), same) >= enough
		})
	}
	switch {
	case q.has(other), len(q.words) == 0 && q.has(look) && (q.has(take) || q.has(them) && !q.has(ask|undo)): // "I want them all"
		return "I cannot help with that. " + about, nil

	case q.has(cart|yours) && !q.has(take):
		return onPages, nil

	case q.has(sending) && !q.has(take):
		return "Shipping is " + shop.ShippingCost.Dollars() + ", and free for very large orders. But this is a demo shop, so nothing is sent.", nil

	case earlier && !q.has(ask) && slices.ContainsFunc(gone, func(l shop.Line) bool { return l.Product == meant }): // "make it 3", and the list is in the cart already
		return onPages, nil

	case q.has(undo) && h.made == "" && len(q.words) > 0 && !q.has(it|them|cart|lists):
		if _, how, err := h.find(ctx, q); err != nil || how == inFull { // "remove the brush"
			return onPages, err
		}
		return h.offer(ctx, q) // "I want to remove the knots"

	case q.has(undo) && !q.has(ask) && q.number == 0:
		return h.remove(ctx, q, meant)

	case h.made != "" && len(q.words) == 0 && (q.has(undo) || q.has(more) && (q.number > 0 || q.has(it|them|some))) && !q.has(ask): // "one more", "remove 2 of them"
		return h.inAll(ctx, meant)

	case h.made != "" && h.address != "" && q.has(lists) && !q.has(take|look) && len(q.words) == 0 && q.place == 0 && (q.has(ask) || !earlier):
		return "Your list is here: " + h.address + "/api/checkout/" + h.made, nil

	case earlier && q.place == 0 && !one && q.most != nil && !(q.has(ask) && q.has(it)): // "2 pieces under $10"
		return h.offer(ctx, q)

	case earlier && q.place == 0 && !one && (q.has(ask) && !q.has(take) || q.question && len(q.words) > 0):
		return "Ask me about one of them, for example: how big is the first one?", nil

	case earlier && q.place == 0 && !one:
		return "I do not know which one you mean. Say for example: I take the first one", nil

	case earlier:
		numbers := map[string]int{meant: q.number}
		for _, c := range q.also {
			numbers[t.offered(c.place, "")] = c.number
		}
		products, err := h.shop.Lookup(ctx, slices.Sorted(maps.Keys(numbers)))
		switch {
		case err != nil:
			return "", err
		case q.most != nil && q.place == 0 && (len(products) == 0 || products[0].Price > *q.most && !(q.has(ask) && q.has(it))):
			return h.offer(ctx, q) // "2 pieces under $10" after a list of feeders
		case len(products) < len(numbers):
			return "I do not know which product you mean. " + askFirst, nil
		case q.wants(products, t.before()) && (listed && !described.MatchString(t.last()) || !q.has(sorry) || q.has(take|please)): // "no, the second one" can also be about a price
			return h.list(ctx, q, products, numbers)
		}
		text := ""
		for _, p := range products {
			text += describe(p) + "\n"
			if len(q.words) > 0 || q.has(more) {
				text += details(p) + "\n"
			}
		}
		if listed && gone == nil && len(products) == 1 && products[0].ID == onList && h.address != "" {
			return text + "It is on your list: " + h.address + "/api/checkout/" + h.made, nil
		}
		return text + "To have it on a list, say: I take it", nil

	case len(q.words)+len(q.occasions) > 0, q.most != nil, q.has(look):
		return h.offer(ctx, q)

	case q.has(lists):
		return "There is no list yet. " + askFirst, nil

	case q.has(more):
		return theRest, nil

	case q.has(thanks):
		return "You are welcome.", nil
	}
	return "I am the shop's helper. " + about, nil
}

const (
	askFirst = "First ask me for something, for example: find a brush under 15 dollars"
	theRest  = "For the rest, say more exactly what you need, for example dry food, or look into the catalog."
	onPages  = "I can only find things and put them on a list. Your cart, your orders and your account are on the pages of the shop, and you also order there."
)

// offer says what there is. If it is only one, and the visitor wants to have
// it, it is on a list at once. But "I take it for $6" does not name a thing.
func (h *helper) offer(ctx context.Context, q question) (string, error) {
	all := q
	all.words = slices.Concat(q.occasions, q.words)
	products, how, err := h.find(ctx, all)
	if len(products) == 0 && err == nil && len(q.occasions) > 0 {
		products, how, err = h.find(ctx, q) // this shop has nothing with "gift", so it can be anything
	}
	named := func(p shop.Product) bool { return q.share(p.Title, same) > 0 }
	if err == nil && how == inText && q.has(ask) && q.has(it|them) && !slices.ContainsFunc(products, named) {
		return "I do not know which product you mean. " + askFirst, nil // "How big is it?", and nothing was there before
	}
	if err != nil || len(products) == 0 {
		return "I found nothing for that. Try another simple English word, like brush, bowl, litter or food, or a higher price.", err
	}
	h.search = call(strings.Join(q.words, " "), q.most, products[:min(few, len(products))])
	// In "the purr brush, number 3" nobody knows what the 3 is. But the 2 of the Second Chance Floor Spray is in its name.
	inName := func(p shop.Product) bool {
		return slices.ContainsFunc(shop.Words(p.Title), func(w string) bool { return places[w] == q.place })
	}
	if q.has(take) && len(q.words) > 0 && len(products) == 1 && inName(products[0]) && (how == inFull || how == mostly && !q.several && !q.question) {
		return h.list(ctx, q, products, map[string]int{products[0].ID: q.number})
	}
	first, last := "I found this:", "To have one on a list, say for example: I take the first one"
	if len(products) > few {
		products, first, last = products[:few], "I found more than I can show here. Some of it:", last+"\n"+theRest
	}
	lines := []string{first}
	for i, p := range products {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, describe(p)))
	}
	return strings.Join(append(lines, last), "\n"), nil
}

// wants says whether somebody wants to have these products of the talk. "The
// second one, please" is enough for that. But "it looks nice" is no wish, and
// "can I order it by phone?" neither. Words from before are not strange: "show me
// brushes", and then "can I have the second brush?"
func (q question) wants(products []shop.Product, before string) bool {
	strange := slices.ContainsFunc(products, func(p shop.Product) bool { return q.share(p.Title+" "+before, same) < 1 })
	part := slices.ContainsFunc(products, func(p shop.Product) bool { return question{words: q.part}.share(p.Title+" "+before, same) < 1 })
	switch {
	case q.most != nil && slices.ContainsFunc(products, func(p shop.Product) bool { return p.Price > *q.most }):
		return false // "I take the second one, if it is under $10"
	case q.has(take):
		return !q.question || !strange
	case q.question:
		return q.request && !strange && !q.has(ask|look)
	}
	return !q.has(ask) && !part && (q.number > 0 || !q.has(praise) || q.has(please)) && (!strange || q.has(please))
}

// match says how well a product fits the words to look for.
type match int

const (
	inText match = iota // half of them are somewhere in its texts
	inName              // half of them are in its name
	mostly              // more than half of them are
	inFull              // all of them are
)

const enough = 0.5 // of the words

// find looks for products, and returns those that fit best. For the search of
// the shop, one word of many is enough.
func (h *helper) find(ctx context.Context, q question) (best []shop.Product, how match, err error) {
	page, err := h.shop.Search(ctx, shop.Query{Words: strings.Join(q.words, " "), Max: q.most, Limit: 50})
	for _, p := range page.Products {
		name := p.ID + " " + p.Title + " " + strings.Join(p.Categories, " ")
		this := inText
		switch share := q.share(name, same); {
		case share == 1:
			this = inFull
		case share > enough:
			this = mostly
		case share == enough:
			this = inName
		case q.share(strings.Join([]string{name, p.Brand, p.Description, p.Size, p.Colors}, " "), strings.HasPrefix) < enough:
			continue
		}
		if this > how {
			best, how = nil, this
		}
		if this == how {
			best = append(best, p)
		}
	}
	return best, how, err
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

// open returns the list of this talk, or an empty one if it has none that can still change.
func (h *helper) open(ctx context.Context) (shop.PricedCart, error) {
	b, err := h.shop.AgentCart(ctx, h.made)
	if shop.KindOf(err) == shop.NotFound || b.State != shop.Open {
		return shop.PricedCart{}, nil
	}
	return b, err
}

// list puts products on a list, as an agent does, and answers with the link. A
// talk has one list, and it grows until the person has put it into the cart.
func (h *helper) list(ctx context.Context, q question, products []shop.Product, numbers map[string]int) (string, error) {
	if h.address == "" {
		return "This shop does not know its own address, so I cannot make a link for you. Whoever runs it has to set MUSHOP_PUBLIC_URL.", nil
	}
	b, err := h.open(ctx)
	if err != nil {
		return "", err
	}
	said, lines, sold := "", slices.Clone(b.Lines), 0
	if last := len(lines) - 1; last >= 0 && (q.has(instead) || q.has(sorry) && !q.adds && h.talk.together(lines[last].Product, products[0].ID)) {
		if _, again := numbers[lines[last].Product]; !again {
			lines = lines[:last]
		}
	}
	for _, p := range products {
		number := numbers[p.ID]
		if beside := (question{words: q.of}); beside.share(p.ID+" "+p.Title+" "+strings.Join(p.Categories, " "), same) == 0 {
			number = 0 // "I need it by December 24", "send it to 12 Main Street"
		}
		if i := slices.IndexFunc(lines, func(l shop.Line) bool { return l.Product == p.ID }); i >= 0 {
			if q.adds && (number > 0 || q.has(more)) {
				return h.inAll(ctx, p.ID)
			}
			number = cmp.Or(number, lines[i].Quantity)
			lines = slices.Delete(lines, i, i+1) // the last line is what somebody has named last
		}
		number = min(max(number, 1), shop.MaxQuantity)
		switch {
		case p.Stock == 0:
			said += p.Title + " is sold out. "
			sold++
			continue
		case p.Stock < number:
			said += fmt.Sprintf("There are only %d in stock. ", p.Stock)
		}
		lines = append(lines, shop.Line{Product: p.ID, Quantity: min(number, p.Stock)})
	}
	if sold == len(products) {
		return said + "Ask me for something else.", nil
	}
	return h.fill(ctx, b.ID, lines, said)
}

// inAll asks for the number of pieces. It names the product, so that "3 of them" is about this one.
func (h *helper) inAll(ctx context.Context, id string) (string, error) {
	products, err := h.shop.Lookup(ctx, []string{id})
	if err != nil || len(products) == 0 {
		return "I do not know which one you mean. Say for example: remove the first one, or: I take 2 of the first one", err // right after "I take both"
	}
	return describe(products[0]) + "\nTell me how many you want in all, for example: I take 3 of them", nil
}

// remove takes things off the list again, but only if it is clear which.
func (h *helper) remove(ctx context.Context, q question, meant string) (string, error) {
	b, err := h.open(ctx)
	if err != nil || len(b.Items) == 0 {
		return onPages, err
	}
	var ids []string
	named := 0
	for n, i := range b.Items {
		id := i.Product.ID
		is := false
		switch {
		case len(q.words) > 0: // "remove the comb", but not if there are two
			if is = q.share(i.Product.Title, same) == 1; is {
				named++
			}
		case q.place > 0: // the first one of the list, or of those that the helper has found? If that is not the same, nobody knows.
			for _, c := range append(q.also, choice{place: q.place}) {
				offered := h.talk.offered(c.place, "")
				is = is || n+1 == c.place && id == cmp.Or(offered, id) || c.place > len(b.Items) && id == offered
			}
		case q.has(look), q.has(lists) && !q.has(it|some): // "remove everything", "empty the list"
			is = true
		case q.has(them): // if they are all that is on the list
			is = !slices.ContainsFunc(b.Items, func(i shop.Item) bool { return !strings.Contains(h.talk.shown(), " ("+i.Product.ID+")") })
		case q.has(it | some):
			is = id == meant
		}
		if is {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || named > 1 {
		return "I do not know what to take off your list. Say for example: remove the " + b.Items[len(b.Items)-1].Product.Title, nil
	}
	return h.fill(ctx, b.ID, slices.DeleteFunc(slices.Clone(b.Lines), func(l shop.Line) bool { return slices.Contains(ids, l.Product) }), "")
}

// fill makes a list, or changes the one with this id, and says what is on it.
func (h *helper) fill(ctx context.Context, id string, lines []shop.Line, said string) (string, error) {
	if !h.lists.Take() {
		return "I have made too many lists. Ask me again in a few seconds.", nil
	}
	b, err := h.shop.FillAgentCart(ctx, id, lines)
	if err != nil {
		return "", err
	}
	var things []string
	for _, i := range b.Items {
		things = append(things, fmt.Sprintf("%d x %s", i.Quantity, i.Product.Title))
	}
	last := len(things) - 1
	switch {
	case last < 0:
		return "Now there is nothing on your list.", nil
	case last > 0:
		things = append(things[:last-1], things[last-1]+" and "+things[last])
	}
	has := "Now your list has "
	if id == "" {
		has = "I made a list for you with "
	}
	return fmt.Sprintf("%s%s%s, %s with shipping. Nothing is ordered yet. You can put it into your cart here: %s/api/checkout/%s",
		said, has, strings.Join(things, ", "), b.Sums.Total.Dollars(), h.address, b.ID), nil
}

// describe writes down a product. The id at the end is for offered.
func describe(p shop.Product) string {
	stock := fmt.Sprintf("%d in stock", p.Stock)
	if p.Stock == 0 {
		stock = "sold out"
	}
	return fmt.Sprintf("%s, %s, %s (%s)", p.Title, p.Price.Dollars(), stock, p.ID)
}

// details has what else there is to say about it.
func details(p shop.Product) string {
	text := p.Description
	for _, part := range [][2]string{{"Size", p.Size}, {"Weight", p.Weight}, {"Colors", p.Colors}} {
		if part[1] != "" {
			text += " " + part[0] + ": " + part[1] + "."
		}
	}
	return text
}

var described = regexp.MustCompile(`(?m)^(?:(\d)\. )?.+, \$.+ \(([A-Za-z0-9._-]+)\)$`)

// offered returns the id of the product that the helper has named last, with this
// number and this price. 0 and "" stand for any: of a list, the first one. A
// number belongs to the last answer that has numbers.
func (t talk) offered(number int, price string) string {
	for _, m := range slices.Backward(t.Messages) {
		if m.Role != "assistant" {
			continue
		}
		if id := pick(m.text(), number, price); id != "" || number > 0 && price == "" && pick(m.text(), 1, "") != "" {
			return id
		}
	}
	return ""
}

// pick does the same with one answer.
func pick(answer string, number int, price string) string {
	for _, line := range described.FindAllStringSubmatch(answer, -1) {
		if (number == 0 || line[1] == strconv.Itoa(number)) && strings.Contains(line[0], price) {
			return line[2]
		}
	}
	return ""
}

// shown returns the last answer that has a product in it.
func (t talk) shown() string {
	for _, m := range slices.Backward(t.Messages) {
		if text := m.text(); m.Role == "assistant" && described.MatchString(text) {
			return text
		}
	}
	return ""
}

// together says whether the helper has named both of these products in one answer.
func (t talk) together(one, other string) bool {
	return slices.ContainsFunc(t.Messages, func(m message) bool {
		text := m.text()
		return m.Role == "assistant" && strings.Contains(text, " ("+one+")") && strings.Contains(text, " ("+other+")")
	})
}

var checkout = regexp.MustCompile(`/api/checkout/(a_\w+)`)

// last returns the last answer that has a product or a list in it.
func (t talk) last() string {
	for _, m := range slices.Backward(t.Messages) {
		if text := m.text(); m.Role == "assistant" && (described.MatchString(text) || checkout.MatchString(text)) {
			return text
		}
	}
	return ""
}

// list returns the id of the list that the helper has made last.
func (t talk) list() string {
	for _, m := range slices.Backward(t.Messages) {
		if found := checkout.FindStringSubmatch(m.text()); found != nil && m.Role == "assistant" {
			return found[1]
		}
	}
	return ""
}

// before returns all that the visitor has written before the last question.
func (t talk) before() string {
	var all []string
	for _, m := range t.Messages {
		if m.Role == "user" {
			all = append(all, m.text())
		}
	}
	return strings.Join(all[:max(0, len(all)-1)], " ")
}

// question returns what the visitor has written last, or 1 question before that.
func (t talk) question(before int) string {
	for _, m := range slices.Backward(t.Messages) {
		if m.Role != "user" {
			continue
		}
		if before == 0 {
			return m.text()
		}
		before--
	}
	return ""
}
