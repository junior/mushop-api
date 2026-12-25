package helper

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/junior/mushop-api/internal/shop"
)

// meaning is what a word tells the helper, if it is not a word to look for.
type meaning uint

const (
	take   meaning = 1 << iota // put it on a list
	ask                        // only say something about it
	it                         // something that was offered before
	look                       // see what there is
	thanks                     // nothing more
	other                      // something that the helper cannot do
	small  meaning = 0         // nothing that matters
)

var vocabulary = map[meaning]string{
	take:   "take buy order add put cart basket checkout purchase",
	ask:    "how what whats which who why is isnt are arent do does did dont not no tell show about much price prices cost costs expensive stock available left",
	it:     "it its this that them these those they one ones pieces pcs times x",
	look:   "all everything anything products catalog catalogue sell sells offer offers recommend suggest",
	thanks: "thanks thank thx bye goodbye",
	other: "orders refund return cancel delete track delivery shipping discount coupon account password login pay card human person " +
		"ship over above least more cheaper cheapest both last",
	small: "a an the and or of for from with in into on at to by so but if i im id ill ive we me my mine us our you your youre he she " +
		"am be was were can could would should will may have has had got get gets give gimme want wanna need like love looking search find see " +
		"hi hello hey help please pls yes yeah yep ok okay then now there here some something someone any just only also else really very many most good best nice " +
		"cat cats kitty pet pets shop store item items piece number - under below less than up max between cheap ai bot robot real time day",
}

// meanings has the same, the other way round.
var meanings = map[string]meaning{}

func init() {
	for m, words := range vocabulary {
		for word := range strings.FieldsSeq(words) {
			meanings[word] = m
		}
	}
}

var (
	places  = map[string]int{"first": 1, "1st": 1, "second": 2, "2nd": 2, "third": 3, "3rd": 3, "fourth": 4, "4th": 4, "fifth": 5, "5th": 5}
	numbers = map[string]int{"two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12}
)

const (
	amount = `(\d{1,9}(?:[.,]\d\d?)?)`
	start  = `(^|[^-\w])` // the 301 of "MU-301" is no price
	count  = `(\d{1,9}|two|three|four|five|six)`
	nth    = `(first|second|third|fourth|fifth|[1-5](?:st|nd|rd|th)|number (?:\d|one|two|three|four|five))\b`
)

var (
	price = regexp.MustCompile(`\$ ?` + amount)
	limit = regexp.MustCompile(`(?:under|below|than|up to|at most|max) ` + amount)

	thousands = regexp.MustCompile(`\d(?:[,.'\x{2019}]\d{3})+`) // 1,000 and 1.000 and 1'000
	signs     = strings.NewReplacer(",", "", ".", "", "'", "", "\u2019", "")
)

// oneWay writes numbers in one way, one step after the other: "2" for pieces,
// "number 2" for a place in a list, "$10" for a price. A whole number without a
// sign can be anything: "2 to 4 bowls", "a cat of 7 years".
var oneWay = []struct {
	from *regexp.Regexp
	to   string
}{
	// 2x, 2 times, x2: 2 pieces, but 60x45 is a size. The comma keeps "the first item 2 times" apart.
	{regexp.MustCompile(start + `(?:` + count + `(?:x(\D|\d+[.,]\d\d|$)| times| pieces?| pcs)|x(\d))`), `$1, $2 pieces $3$4`},
	// #2, item 2, item two: number 2
	{regexp.MustCompile(`#|item (\d|two|three|four|five)`), `number $1`},
	// number: 2: 2
	{regexp.MustCompile(`number ?:`), ``},
	// a sub-10 dollar brush: under 10 dollars
	{regexp.MustCompile(`(?:sub|under)-`), `under `},
	// between 5 and 10 dollars: 5 to 10 dollars
	{regexp.MustCompile(`between(\D{0,20}` + amount + `\D*) and`), `$1 to`},
	// 10 US dollars: 10 $
	{regexp.MustCompile(`usd|bucks|(?:\bus[ -]?)?(?:dollars?|\$)`), `$$`},
	// 10 $: $ $10, and 5-10 $: $5 $10
	{regexp.MustCompile(start + `(?:` + amount + `[ $]*- ?)?` + amount + ` ?\$(\D|$)`), `$1$$$2 $$$3$4`},
	// 9.40: $9.40
	{regexp.MustCompile(start + `(\d{1,9}[.,]\d\d)`), `$1$$$2`},
	// $5 to 10: $5 $10
	{regexp.MustCompile(`(\$ ?` + amount + `) ?(?:-|to) ?` + amount), `$1 $$$3`},
	// 5 to $10: $5 $10
	{regexp.MustCompile(start + amount + `(?:-| ?(?:to|or) ?)\$`), `$1$$$2 $$`},
	// not number 1, don't take the first one: nobody wants what is behind "not"
	{regexp.MustCompile(`\b((?:can)?not|(?:do|wo|ca)n['\x{2019}]?t|instead of) (?:the )?(?:number )?\w+`), `$1`},
	// 2 of the first: first times 2, which says whose number it is
	{regexp.MustCompile(count + ` (?:pieces|x|of) +(?:of )?(?:the )?` + nth), `$2 times $1`},
}

// question is what the helper makes of a sentence.
type question struct {
	words   []string    // to look for
	most    *shop.Cents // that it may cost
	meaning meaning     // of all other words together
	place   int         // 2 for "the second one"
	number  int         // 2 for "two of them"
}

func (q question) has(m meaning) bool { return q.meaning&m != 0 }

func understand(text string) question {
	var q question
	text = thousands.ReplaceAllStringFunc(strings.ToLower(text), signs.Replace)
	for _, step := range oneWay {
		text = step.from.ReplaceAllString(text, step.to)
	}
	for _, kind := range []*regexp.Regexp{price, limit} { // "up to 20 pounds" counts only if nothing says dollars
		if found := kind.FindAllStringSubmatch(text, -1); found != nil && q.most == nil {
			var most float64 // of two prices, the higher one
			for _, match := range found {
				n, _ := strconv.ParseFloat(strings.Replace(match[1], ",", ".", 1), 64)
				most = max(most, n)
			}
			q.most = new(shop.Cents(math.Round(100 * most)))
		}
		text = kind.ReplaceAllString(text, " ")
	}
	// chosen: q.place is settled. taken: it is the place that was named last. own: the number of pieces that stands with it.
	words, chosen, taken, own := shop.Words(text), false, true, 0
	for i, word := range words[:min(50, len(words))] { // so many words are enough to ask for something
		if word == "order" && i > 0 && slices.Contains([]string{"my", "an", "the"}, words[i-1]) {
			word = "orders" // not something to do, but something that was done
		}
		m, known := meanings[word]
		n, err := strconv.Atoi(word)
		if err != nil {
			n = numbers[word]
		}
		place := places[word]
		if i > 0 && words[i-1] == "number" && (n > 0 || word == "one") {
			place = max(n, 1)
		}
		switch {
		case place > 0:
			if taken = !chosen; taken { // "number 1 is nice, but I take number 2": the first one after "take", or else the last one
				q.place, chosen, own = place, q.has(take), 0
			}
		case n > 0 && i > 0 && words[i-1] == "times": // 2 of the first one
			if taken { // not "... and 2 of the second one"
				own = n
			}
		case n > 0, err == nil:
			if taken || q.number == 0 { // not the 1 of "I take the first one x2 and the second one x1"
				q.number = n
			}
		case known:
			q.meaning |= m
		default:
			q.words = append(q.words, word)
		}
	}
	q.number = cmp.Or(own, q.number)
	return q
}

// fits says whether at least half of the words to look for are in a text.
func (q question) fits(text string, alike func(have, want string) bool) bool {
	have, found := shop.Words(text), 0
	for _, word := range q.words {
		if slices.ContainsFunc(have, func(h string) bool { return alike(h, stem(word)) }) {
			found++
		}
	}
	return 2*found >= len(q.words)
}

// stem makes the same of "brush" and "brushes".
func stem(word string) string { return strings.TrimSuffix(strings.TrimSuffix(word, "s"), "e") }
