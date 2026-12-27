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
	take     meaning = 1 << iota // put it on a list
	undo                         // take it off again
	instead                      // in place of what came there last
	sorry                        // the same, if it is one of several that the helper has named together
	ask                          // only say something about it
	it                           // what the helper has named last
	them                         // all that it has named last
	some                         // one or some of that
	look                         // see what there is
	more                         // see more of it
	thanks                       // nothing more
	lists                        // the list that the helper has made
	cart                         // the cart, which the helper cannot see
	yours                        // other things of a visitor that it cannot see
	sending                      // how things get to them, and what that costs
	other                        // something that the helper cannot do
	occasion                     // what it is for. It can also be the name of a category
	please                       // a wish, also without a verb
	praise                       // and this is none: "it looks nice"
	small    meaning = 0         // nothing that matters
)

var vocabulary = map[meaning]string{
	take:     "take buy order add put purchase",
	undo:     "undo",
	instead:  "instead rather meant",
	sorry:    "sorry oops nope wait actually",
	ask:      "how what whats where wheres when which who why is isnt are arent do does doesnt did dont cant cannot wont not tell show view see compare decide change describe details info check already about much price prices cost costs expensive stock available left",
	it:       "it its this",
	them:     "them these those they difference",
	some:     "that one ones pieces pcs times x quantity qty",
	look:     "all everything anything products catalog catalogue sell sells offer offers recommend suggest",
	more:     "more rest another",
	thanks:   "thanks thank thx bye goodbye done finished",
	lists:    "list total together",
	cart:     "cart checkout",
	yours:    "orders ordered bought refund return cancel delete account address password login register pay card track tracking",
	sending:  "shipping shipped ship delivery deliver delivered arrive arrives",
	other:    "discount coupon human person over above least cheaper cheapest both last without except allergic allergy allergies",
	occasion: "gift gifts present presents birthday christmas",
	please:   "please pls yes yeah yep want wanna need like",
	praise:   "love looks seems nice great good best perfect fine cool sure",
	small: "a an the and plus or of for from with against in into out on at to by so but if i im id ill ive we me my mine us our you your youre he she " +
		"am be was were can could would should will may have has had got get gets give gimme looking search find again around spend anymore " +
		"must maximum budget nothing no hi hello hey help ok okay then now there here some something someone any just only also too as well else other others really very many most " +
		"oh ah aha hm hmm um uh think guess definitely send bring try keep " +
		"cat cats kitty pet pets shop store shopping item items product piece each number numbers - under below less than up max between cheap ai bot robot real time day make makes made",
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
	numbers = map[string]int{"two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12, "couple": 2, "dozen": 12}
)

const (
	amount   = `(\d{1,9}(?:[.,]\d\d?)?)`
	start    = `(^|[^-\w])` // the 301 of "MU-301" is no price
	count    = `(\d{1,9}|two|three|four|five|six)`
	date     = `[1-5](?:st|nd|rd|th)` // or a place in a list
	nth      = `(first|second|third|fourth|fifth|` + date + `|number (?:\d|one|two|three|four|five))\b`
	month    = `(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)`
	fewWords = `two|three|four|five|six|seven|eight|nine|ten|eleven|twelve`

	// In between, "1 and 3" are places in a list: "I take 1 and 3, please". Elsewhere they can be anything: "cats, ages 1 and 3".
	before = `(^|\b(?:take|buy|order|add|put|want|like|have|get|please|yes|ok|numbers?),? )`
	behind = `((?:,? (?:please|thanks|thank you)| (?:to|in|into|on) (?:my |the )?(?:cart|list))*\W*)$`
)

var (
	price = regexp.MustCompile(`\$ ?` + amount)
	limit = regexp.MustCompile(`(?:under|below|than|up to|at most|max) ` + amount)
	// under ten dollars
	inWords = regexp.MustCompile(`\b(under|below|over|above|than|up to|at most|max) (` + fewWords + `)( (?:dollars?|bucks|euros?))\b`)

	// the first one, 2 of the second and the third one
	single   = regexp.MustCompile(nth + `(?: times (\w+))?(?: ones?)?(?:[ ,]+(?:(\w+) pieces|pieces (\d+)))?`)
	together = regexp.MustCompile(`(?:` + single.String() + `[ ,]+(?:the )?)+(?:and|plus)[ ,]+(?:(?:i|i['\x{2019}]?ll|also|then|want|need|take) )*(?:the )?` + single.String())
	verb     = regexp.MustCompile(`\b(?:` + strings.ReplaceAll(vocabulary[take], " ", "|") + `)\b`)

	// How do I order? Should I take it? If I take it, how much is it? I don't want to buy it. In these a verb is no wish.
	asked = regexp.MustCompile(`\b(?:how|whats?|when|wheres?|which|who|why|do|does|did|if|(?:would|might) (?:buy|take|order)(?: \w+)* if|should|not|never|nobody|cannot|(?:do|does|did|wo|ca|could|would|should)n['\x{2019}]?t)\b[^.,;:!?\n]*`)

	// can I wash it, will the second one fit
	asking = regexp.MustCompile(`\?|^(?:\w+ )?(?:can|could|will|would|may|is|are|do|does|did) (?:i|we|you|it|this|that|the|they|these|those|my)\b`)
	// can you make it 2, can I have the second one: these sound like questions, but ask for something
	begging = regexp.MustCompile(`\b(?:can|could) you\b|\b(?:can|could|may) (?:i|we) (?:please |also |just )?(?:have|get)\b`)

	several   = regexp.MustCompile(`\band (?:also )?(?:an?|the|some|\d+|one|` + fewWords + `|\w+teen|(?:twen|thir|for|fif|six|seven|eigh|nine)ty)\b`)
	adds      = regexp.MustCompile(`^and\b|\b(?:add|another|more|also|too|as well|back|again)\b`)
	takesOff  = regexp.MustCompile(`\bundo (?:it|this|that)\b`)
	thousands = regexp.MustCompile(`\d(?:[,.'\x{2019}]\d{3})+`) // 1,000 and 1.000 and 1'000
	signs     = strings.NewReplacer(",", "", ".", "", "'", "", "\u2019", "")
	limits    = strings.NewReplacer(",", " - ", ";", " - ", ".", " - ", ":", " - ", "!", " - ", "?", " - ", "(", " - ", ")", " - ", "\n", " - ", " because ", " - ")
)

// oneWay writes numbers in one way, one step after the other: "2" for pieces,
// "number 2" for a place in a list, "$10" for a price. A whole number without a
// sign can be anything: "2 to 4 bowls", "a cat of 7 years".
var oneWay = []struct {
	from *regexp.Regexp
	to   string
}{
	{regexp.MustCompile(` ?& ?`), ` and `},
	// before 10:30 pm: a time
	{regexp.MustCompile(`\b\d\d?:\d\d\b(?: ?[ap]\.?m\b)?`), ``},
	// five dollars for shipping: these are no pieces
	{regexp.MustCompile(`\b(?:between (?:` + fewWords + `) and |(?:` + fewWords + `) (?:to|or) )?(?:` + fewWords + `) (?:dollars?|bucks|euros?)\b`), ``},
	// I take half a dozen: 6. But "one and a half dozen" is too much for rules.
	{regexp.MustCompile(`\b(?:(?:one|two|three|\d) and a half|\d 1/2|\d[.,]\d) dozen\b`), `over`},
	{regexp.MustCompile(`\b(take|buy|order|add|want|need|get|give me|make (?:it|that)) (?:a )?(?:half|1/2) (?:(?:of )?a )?dozen\b`), `$1 6`},
	{regexp.MustCompile(` ?\* ?(\d)`), ` x $1`},
	// the 22 cm one: the helper does not compare sizes
	{regexp.MustCompile(`\bthe (?:one with )?\d{1,9}(?:[.,]\d+)? ?(?:kg|kilos?|g|grams?|cm|mm|ml|inch|lbs?|lit(?:er|re)s?)(?: ones?\b|\W*$)`), `over`},
	// I take it if it is under 20 cm long: this names no other thing
	{regexp.MustCompile(`\b(it(?: is|['\x{2019}]?s) (?:[a-z]+ ){0,2})\d{1,9}(?:[.,]\d+)? ?(?:cm|mm|inch(?:es)?) (?:long|wide|high|tall|deep)\b`), `$1`},
	// for my 3 cats, 14 years old, 60 x 45 cm: these are no pieces. Kittens and liters are something to look for, too.
	{regexp.MustCompile(`(^|[^-\w$])(?:(?:\d{1,9} ?(?:x|-|and|to) ?)*\d{1,9}(?:[.,]\d+)?|two|three|four|five|six)[ -]?(?:cats|(?:year|month|week|day|hour|minute)s?(?:[ -]old)?|times (?:a|per) (?:day|week)|kgs?|kilos?|g|grams?|cm|mm|ml|inch(?:es)?|lbs?|am|pm|(kittens?|lit(?:er|re)s?))([^-\w]|$)`), `$1$2$3`},
	// under ten: this neither
	{regexp.MustCompile(`\b(under|below) (?:` + fewWords + `)(?: dozen)?\b`), `$1`},
	// the 60 x 45 mat, 60 x 45 is big enough, 100%: these neither. But "$10 x 12" are 12 pieces.
	{regexp.MustCompile(`\b(an?|the) \d\d+ ?x ?\d\d+\b|(?:^|[ (])\d\d+ ?x ?\d\d+( (?:is|are|would|will))\b|\b\d+ ?%`), `$1$2`},
	// 1.5 of them: nobody can have a part of a thing
	{regexp.MustCompile(`(^|[^-\w$.,/])\d{1,9}\.\d (pieces?|of (?:them|these|those|the ` + nth + `))\b`), `${1}over $2`},
	// 2 bags, 3 boxes of it: 2 pieces, 3 pieces of it
	{regexp.MustCompile(count + ` (?:(?:bags?|packs?|packages?|packets?|units?)\b|(?:box(?:es)?|cans?|tins?|pouch(?:es)?|jars?|bottles?)( of)\b)`), `$1 pieces$2`},
	// 2x, 2 times, x2: 2 pieces, but 60x45 is a size. The comma keeps "the first item 2 times" apart.
	{regexp.MustCompile(start + `(?:` + count + `(?:x(\D|\d+[.,]\d\d|$)| times| pieces?| pcs)|x(\d))`), `$1, $2 pieces $3$4`},
	{regexp.MustCompile(`\b1 time\b`), `, 1 pieces`},
	{regexp.MustCompile(`\bas well as\b`), `and`},
	{regexp.MustCompile(`\btwice\b`), `, 2 pieces`},
	// #2, no. 2, item 2, option two: number 2
	{regexp.MustCompile(`#|(?:\bno\. ?|\bnr\.? ?|item |option )(\d|one|two|three|four|five)`), `number $1`},
	// number: 2: 2
	{regexp.MustCompile(`number ?:`), ``},
	// a sub-10 dollar brush: under 10 dollars
	{regexp.MustCompile(`(?:sub|under)-`), `under `},
	// between 5 and 10 dollars, from 5 up to 10 dollars: 5 to 10 dollars. But "5 up to $10" are 5 pieces.
	{regexp.MustCompile(`between(\D{0,20}` + amount + `\D*) and`), `$1 to`},
	{regexp.MustCompile(`from(\D{0,20}` + amount + `\D*) up to`), `$1 to`},
	// 10 US dollars: 10 $. The shop knows no other money.
	{regexp.MustCompile(`usd|bucks|euros?\b|[\x{20ac}\x{a3}]|(?:\bus[ -]?)?(?:dollars?|\$)`), `$$`},
	// 10 $: $ $10, and 5-10 $: $5 $10
	{regexp.MustCompile(start + `(?:` + amount + `[ $]*- ?)?` + amount + ` ?\$(\D|$)`), `$1$$$2 $$$3$4`},
	// 6 dollars 50: $6.50
	{regexp.MustCompile(`(\$ ?\d{1,9}) (?:and )?(\d\d)(?: cents?)?(\W*)$`), `$1.$2$3`},
	// 9.40: $9.40
	{regexp.MustCompile(start + `(\d{1,9}[.,]\d\d)`), `$1$$$2`},
	// $5 to 10: $5 $10
	{regexp.MustCompile(`(\$ ?` + amount + `) ?(?:-|to) ?` + amount), `$1 $$$3`},
	// 5 to $10: $5 $10
	{regexp.MustCompile(start + amount + `(?:-| ?(?:to|or) ?)\$`), `$1$$$2 $$`},
	// I take 1.5, make it 2.5: a part of a thing again. But "I need 3.5 oz tins" is about tins.
	{regexp.MustCompile(`(^|\b(?:take|buy|order|add|put|want|need|get|give me|make it|it to) )\d{1,9}[.,]\d` + behind), `${1}over$2`},
	// I don't want it, I don't need the comb anymore: remove it
	{regexp.MustCompile(`\bi (?:do not|don['\x{2019}]?t|no longer) (?:want|need) (?:(it|this|that|them|(?:the )?` + nth + `(?: one)?)(?: any ?more)?|(the [^,;.!?]+) any ?more)\W*$`), `remove $1$3`},
	// I can't find a brush: that is no "no"
	{regexp.MustCompile(`\bcan(?:not|['\x{2019}]?t) (find|log|sign|login)\b`), `$1`},
	// chicken-free food, or food but not chicken: no chicken
	{regexp.MustCompile(`\b(\w+-|(?:chicken|fish|grain|gluten) )free (food|kibble)`), `no $1`},
	{regexp.MustCompile(`\bbut not (\w+\W*)$`), `but no $1`},
	{regexp.MustCompile(`\b(?:no|not|non|avoid|hates?)[ -](?:with |from |of |any )?(?:chicken|fish|salmon|tuna|turkey|rabbit|duck|meat|grain|gluten)\b`), ` without `},
	// 1 instead of 2, the second one instead of the first
	{regexp.MustCompile(`\binstead of (?:it|this|that|one|two|three|four|five|six|\d{1,9}|(?:the )?` + nth + `)\b(?: ones?)?`), `sorry please`},
	{regexp.MustCompile(`\binstead of\b`), `over`},
	// not number 1, don't take the first one: nobody wants what is behind "not"
	{regexp.MustCompile(`\b((?:can)?not|(?:do|does|wo|ca)n['\x{2019}]?t) (?:(?:the one (?:for|at) )?\$[$\d.,]*\d|(?:the |too )?(?:number )?\w+)`), `$1`},
	// I don't want any fish: not fish
	{regexp.MustCompile(`\b(no|(?:can)?not|(?:do|does|did|wo|ca)n['\x{2019}]?t) (?:an?|any|the|some)\b`), `$1`},
	// no more than 10 dollars, I don't want to pay over 10 dollars: at most 10 dollars
	{regexp.MustCompile(`(\b(?:no|nothing|(?:can)?not|\w+n['\x{2019}]t|dont|cant)\b[^,;.!?]*?)(?: (?:pay|spend|cost))? (?:more than|over|above)\b`), `$1 at most`},
	// more than 10 dollars, the more expensive one: the helper knows only how much it may cost
	{regexp.MustCompile(`\bmore than\b|\b(?:more|most|less|least) expensive\b`), `over`},
	// anything but fish, everything else, nothing with fish: no rule can tell what has none in it
	{regexp.MustCompile(`\b(?:all|anything|everything) (?:but|except)\b|\beverything else\b|\bnothing with\b|\b(?:other than|apart from)\b`), `without`},
	// great, the second one: the second one. But "it is great" is no wish, and "I like it" neither.
	{regexp.MustCompile(`^(?:(?:ok|okay|oh|ah),? )?(?:great|perfect|nice|good|fine|cool|sure)[,.!]+ `), ``},
	{regexp.MustCompile(`\b(i|we) (?:really )?like\b`), `$1 love`},
	{regexp.MustCompile(`\blooks? like\b`), `looks`},
	// I had the first one, I've got it: that is no wish either
	{regexp.MustCompile(`^(?:i think )?i(?:['\x{2019}]ve)? (?:have|had|got) (?:got |had )?((?:the )?` + nth + `|it\b)`), `love $1`},
	// the first or the second one, would you take it: nobody has chosen yet
	{regexp.MustCompile(nth + `(?: ones?)?,? or (?:(?:the|maybe|better) )*` + nth), `which of them`},
	{regexp.MustCompile(`\bwould you (?:rather |also )?(?:buy|take|prefer|choose|pick)\b`), `which`},
	{regexp.MustCompile(`\b(?:choose|pick|decide) between\b`), `which of`},
	// what did I pick so far, can I pick it up: the list, and the delivery
	{regexp.MustCompile(`\bwhat (?:do|did|have) i (?:have|got|take|taken|pick|picked)(?: so far| now| already)?\W*$`), `show the list`},
	{regexp.MustCompile(`\bpick (?:it|them|this|that) up\b|\bpick up (?:it|them)\b`), `delivery`},
	// I go with the first one, I pick it: I want it
	{regexp.MustCompile(`\b(?:go(?:ing)? (?:with|for)|prefer|choose|pick)\b`), `want`},
	// on second thought, one second, for the first time, the third floor, first I need: these are no places
	{regexp.MustCompile(`\bon second thoughts?\b|\b(?:one|just a|wait a) second\b|\bat first\b|\bfirst of all\b|` + nth + ` (?:time|floor|few)\b|^first,? (?:i|we)\b`), ``},
	// by January 1st, before the 2nd, the 3rd of May, 4th Avenue: these neither. But "the second may be better" is about the second one.
	{regexp.MustCompile(`\b(?:(?:by|before|until|till|on) )?(?:the )?(?:` + nth + ` of (?:` + month + `|may)|` + date + ` ` + month + `)\b`), ``},
	{regexp.MustCompile(`\b(?:` + month + `|may)\.? ` + nth + `|\b(?:by|before|until|till) (?:the )?` + date + `\b(?: may\b)?|\bon (?:the )?` + date + `(?: may\b|\W*$)|\b(it) (?:on|for) (?:the )?` + date + `\b`), `$2`},
	{regexp.MustCompile(`\b(?:by|before|until|till) the (?:first|second|third|fourth|fifth)\W*$`), ``},
	{regexp.MustCompile(`\b` + date + ` (street|avenue|ave|road)\b`), `$1`},
	// no, the second one: that instead
	{regexp.MustCompile(`^no(?:[,.!]+| (i |(?:the )?` + nth + `))`), `sorry $1`},
	{regexp.MustCompile(`\bchange (it|this|that) (?:in)?to\b`), `instead $1`},
	// the second one, no, the first one: too much for rules
	{regexp.MustCompile(nth + `(?: one)?,? (?:no|sorry|wait|oops),`), `over`},
	{regexp.MustCompile(nth + `(?: one)?[-,.;! ]+(?:oh,? )?(?:(?:no|nope|sorry|wait|oops|actually|i mean|i meant)\b[-,.;! ]+)+(?:i (?:want|take) )?(?:the )?` + nth), `over`},
	// Can I take a look at it? Do I pay for shipping?
	{regexp.MustCompile(`\b(?:take|have) a (?:\w+ )?look\b`), `view`},
	{regexp.MustCompile(`\bpay for (?:the )?(shipping|delivery)\b`), `$1`},
	// my first cat, a second bowl: that is no place in a list
	{regexp.MustCompile(`\b(an?|my|our|her|his|their|(?:cat|kitten|pet)['\x{2019}]?s) (?:first|second|third|fourth|fifth|` + date + `)\b`), `$1`},
	// my package, the order, did I order it: my orders
	{regexp.MustCompile(`\bmy (?:package|parcel)\b|\b(?:my|an|the|your|is) order\b|\b(?:did|have) i (?:order|buy)\b|\bsend (?:\w+ )?back\b`), `orders`},
	// sign in: login
	{regexp.MustCompile(`\b(?:sign|log) (?:in|out|up)\b`), `login`},
	// that one, the item, how big is that: it
	{regexp.MustCompile(`\b(?:this|that) one\b`), `it`},
	{regexp.MustCompile(`\b(of )the (?:item|product)\b|\bthe (?:item|product)(\W*$|[,;.!?])`), `${1}it$2`},
	{regexp.MustCompile(`\b(is|does|has|can|about) that\b`), `$1 it`},
	// which one, how many do you have: of them
	{regexp.MustCompile(`\bwhich ones?\b`), `which of them`},
	{regexp.MustCompile(`\bhow many (?:do you have|are (?:there|left|in stock))\W*$`), `how many of them`},
	// how big? and the size? how big is it
	{regexp.MustCompile(`^(?:and )?(?:how (\w+)|(?:what(?:['\x{2019}]?s| is| are| about) )?the (price|size|weight|colou?rs?|measurements|dimensions))\W*$`), `how $1$2 is it`},
	// how long does it take, when do I get it: that is about the delivery. "How long does it take to clean?" is not.
	{regexp.MustCompile(`\bhow (?:long|many (?:hours|days|weeks)) (?:does|do|will|would|did) [^,;.!?]*\btake(?: (?:to (?:deliver|ship|arrive|get)|until|till)\b[^,;.!?]*)?([,;.!?]|$)|\bwhen (?:do|will|can|would) (?:i|we) (?:get|have|receive)\b`), `how delivery$1`},
	// something else, what else: more
	{regexp.MustCompile(`\b(?:some|any)thing else\b|\bwhat else\W*$`), `more`},
	// what do you have? what can I buy? But "what do you have for kittens?" is about kittens.
	{regexp.MustCompile(`\bwhat (?:else )?(?:do you have|can i (?:buy|get|order|take))\b`), `what products`},
	// in my basket: in my cart. But cats sleep in a basket, too.
	{regexp.MustCompile(`\b(?:my|the|to|in|into|shopping) basket\b`), `cart`},
	{regexp.MustCompile(`^(?:in|into|to) (?:my |the )?cart\b`), `put it into my cart`},
	// make me a list: put it there. But "list them" and "a list of all bowls" show them.
	{regexp.MustCompile(`\blist (?:of )?(them|all|every\w*|your|some)\b`), `show $1`},
	{regexp.MustCompile(`\bmake (?:me )?(?:an? |the |my )?(?:shopping )?list\b`), `put`},
	// 2 in all: 2 pieces
	{regexp.MustCompile(`(^|[^-\w$.,])` + count + ` (?:of (?:it|them|these|those) )?(?:in (?:all|total)|all? ?together)\b`), `$1$2 pieces`},
	// how much is it all together, how much is it in all? The list says that.
	{regexp.MustCompile(`(?:\b(?:it|this|that|they) (?:costs? )?)?\b(?:all? ?together\b|in all\W*$)`), `together`},
	// how do I check out? But "check out the bowls" is about bowls.
	{regexp.MustCompile(`\bcheck out(?:,? (?:now|please))*\W*$`), `checkout`},
	// open it, after "your list is here"
	{regexp.MustCompile(`^(?:please |can you )?open (?:it|the link)\W*$`), `the list`},
	// open my cart, take me to the checkout: that is a way to go, and nothing to look for or to have
	{regexp.MustCompile(`\b(?:go|open|proceed|continue|update|(?:take|bring|send) me)\b((?: \w+){0,3} (?:cart|checkout|list)\b)`), `what$1`},
	// the size of the second one, a closer look at it: that is a question, also with "please"
	{regexp.MustCompile(`\b((?:know|explain|read|open|look at|help (?:me )?with|(?:information|reviews?|pictures?|photos?|images?|size|weight|colou?rs?|measurements|dimensions|brand|name) (?:of|on|about|for)) (?:the )?(?:` + nth + `|it\b))`), `show $1`},
	// place order: at the checkout
	{regexp.MustCompile(`\bplace order\b`), `checkout`},
	// that's all: thanks
	{regexp.MustCompile(`\bthat(?: is|['\x{2019}]?s) (?:all|it|enough)\b|\bnothing (?:else|more)\b`), `thanks`},
	// take it off the list, remove the brush, empty my cart: undo it. But "remove hair" is about brushes.
	{regexp.MustCompile(`\btake (?:(?:off|out) (it|that|the|my|number)\b|((?:\w+ ){1,5}?)(?:off|out|back)\b)|\bget (it|that|this|them) (?:off|out)\b`), `remove $1$2$3`},
	// undo, forget it: that does not say what
	{regexp.MustCompile(`\b(?:undo|forget)(?: (?:it|this|that))\b|\bundo\b`), `undo`},
	{regexp.MustCompile(`\b(?:(?:remove|delete|forget|drop) (it|this|that|these|those|them|the|my|all|everything|number|one|two|three|\d)|(?:empty|clear) ((?:my |the |this )?(?:cart|list)))\b`), `undo $1$2`},
	// one of each, all four, the other one: the helper cannot tell what that is
	{regexp.MustCompile(`\bof each\b|\ball (?:four|five|4|5)\b|\bthe others?\b`), `over`},
	// both, the first two, 1, 2 and 3: number 1 and number 2 ...
	{regexp.MustCompile(before + `(?:both|(?:these|those) two)(?: of (?:them|these|those|the))?((?: \w+)?)` + behind), `${1}number 1 and number 2$2$3`},
	{regexp.MustCompile(`\b(?:the )?first (?:two|2)\b(?: ones)?`), `number 1 and number 2`},
	{regexp.MustCompile(`\b(?:the first|first|all) (?:three|3)\b(?: ones)?(?: of them)?`), `number 1, number 2 and number 3`},
	{regexp.MustCompile(before + `(\d), (\d),? and (\d)` + behind), `${1}number $2, number $3 and number $4$5`},
	{regexp.MustCompile(before + `(\d),? and (\d)` + behind), `${1}number $2 and number $3$4`},
	{regexp.MustCompile(`(^|\b(?:take|buy|order|add|want|numbers) )(\d), (\d)` + behind), `${1}number $2 and number $3$4`}, // but "number 1, 2" is 2 pieces
	// one less: that is no number in all, like "one more"
	{regexp.MustCompile(`\b(one|` + strings.Trim(count, "()") + `) (?:less|fewer)(\W*(?:please|thanks|of\b.*)?)$`), `$1 more$2`},
	// I take one, just two: 1 piece, 2 pieces. But "I take 2" can be the second one.
	{regexp.MustCompile(`\b(take|just|only|need|want|buy|order|add|it|undo) one\b`), `$1 1 pieces`},
	{regexp.MustCompile(`\b(just|only) ` + count + `\b`), `$1 $2 pieces`},
	// 2 at $14.80 each: 2 pieces
	{regexp.MustCompile(count + ` ((?:at|for) \$\S+ each)\b`), `$1 pieces $2`},
	// one of the first: 1 of the first
	{regexp.MustCompile(`\bone (of (?:the )?` + nth + `)`), `1 $1`},
	// 2 of the first: first times 2, which says whose number it is
	{regexp.MustCompile(count + ` (?:pieces|x|of) +(?:of )?(?:the )?` + nth), `$2 times $1`},
}

// question is what the helper makes of a sentence.
type question struct {
	words     []string    // to look for
	occasions []string    // to look for as well, but anything can be a gift
	most      *shop.Cents // that it may cost
	meaning   meaning     // of all other words together
	place     int         // 2 for "the second one"
	number    int         // 2 for "two of them"
	of        []string    // the words beside that number, "big" and "combs" for "3 big combs"
	part      []string    // what they want of that place, "video" for "a video of the second one, please"
	also      []choice    // the others of "the first, the second and the third one"
	several   bool        // "the comb and the nail clipper"
	adds      bool        // "one more", "the comb, too"
	question  bool        // "will the second one fit?"
	request   bool        // "can I have the second one?"
}

// choice is one of several, with the number of pieces that somebody wants, or 0.
type choice struct{ place, number int }

// pieces is a number, with the words beside it. It is sure if it stands with a place: "the first one, 2 pieces".
type pieces struct {
	number int
	of     []string
	sure   bool
}

func (q question) has(m meaning) bool { return q.meaning&m != 0 }

func understand(text string) question {
	var q question
	text = thousands.ReplaceAllStringFunc(strings.ToLower(text), signs.Replace)
	// The rules for prices know digits only.
	text = inWords.ReplaceAllStringFunc(text, func(found string) string {
		part := inWords.FindStringSubmatch(found)
		return part[1] + " " + strconv.Itoa(numbers[part[2]]) + part[3]
	})
	for _, step := range oneWay {
		text = step.from.ReplaceAllString(text, step.to)
	}
	text = asked.ReplaceAllStringFunc(text, func(question string) string { return verb.ReplaceAllString(question, "") })
	// In "the first and the second one look good, I take the third one" nobody wants the first two.
	if at := together.FindStringIndex(text); at != nil && (verb.MatchString(text[:at[0]]) || !verb.MatchString(text)) {
		for _, one := range single.FindAllStringSubmatch(text[at[0]:at[1]], -1) {
			chosen := choice{place: number(strings.TrimPrefix(one[1], "number "))}
			if pieces := one[2] + one[3] + one[4]; pieces != "" {
				chosen.number = number(pieces)
			}
			q.also = append(q.also, chosen)
		}
		q.part = inFront(shop.Words(limits.Replace(text[:at[0]])))
		text = text[:at[0]] + text[at[1]:]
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
		text = kind.ReplaceAllString(text, " - ") // so that the 2 of "for $9.40 2 brushes" does not belong to "for"
	}
	q.question, q.request = asking.MatchString(text), begging.MatchString(text)
	q.several, q.adds = several.MatchString(text), adds.MatchString(text)
	// chosen: q.place is settled. last: the place that was named last, or 0 if a verb of taking came after it. at: where
	// that was. counts: how many of each place, and of 0 if there is no place yet.
	words, chosen, last, at, counts := shop.Words(limits.Replace(text)), false, 0, 0, map[int]pieces{}
	named := map[int]bool{}                            // all places
	for i, word := range words[:min(50, len(words))] { // so many words are enough to ask for something
		m, known := meanings[word]
		n, err := strconv.Atoi(word)
		if err != nil {
			n = numbers[word]
		}
		place := places[word]
		if i > 0 && words[i-1] == "number" && (n > 0 || word == "one") {
			place = number(word)
		}
		switch {
		case place > 0:
			named[place] = true
			if q.place > 0 && praised(words, i) {
				continue
			}
			if last, at = place, i; !chosen { // "number 1 is nice, but I take number 2": the first one after "take", or else the last one
				q.place, q.part, chosen = place, inFront(words[:i]), q.has(take)
			}
		case n > 0 && i > 0 && words[i-1] == "times": // 2 of the first one
			counts[last] = pieces{number: n, sure: true}
		case n > 0, err == nil:
			if i > 0 && slices.Contains(noPieces, words[i-1]) {
				continue
			}
			// In "I take number 1, number 2 x2" it belongs to number 2, in "I take number 1, number 2 is big, 2 pieces" to number 1.
			right := last > 0 && !slices.ContainsFunc(words[at+1:i], func(word string) bool { return !slices.Contains(joins, word) })
			whose := last
			if chosen && !right {
				whose = q.place
			}
			if !counts[whose].sure {
				counts[whose] = pieces{n, beside(words, i), right}
			}
		case m == occasion:
			q.occasions = append(q.occasions, word)
		case known:
			if q.meaning |= m; m == take && !chosen {
				last = 0 // "number 1 is nice, but I take 2 pieces, number 2"
			}
		default:
			q.words = append(q.words, word)
			// "No fish, please", "I don't want fish": no rule can tell what has none in it. But there is a No Bath Foam.
			if i > 0 && slices.Contains([]string{"no", "not", "cannot", "cant", "dont", "doesnt", "wont"}, words[i-1]) {
				if _, known := meanings[append(words, "")[i+1]]; known || i+1 == len(words) {
					q.meaning |= other
				}
			}
		}
	}
	own, known := counts[q.place]
	if !known {
		own = counts[0]
	}
	q.number, q.of = own.number, own.of
	if len(q.also) > 0 {
		if strings.Contains(text, " each") { // "the first and the second one, 2 pieces each"
			for i, last := range slices.Repeat(q.also[len(q.also)-1:], len(q.also)) {
				q.also[i].number = cmp.Or(last.number, q.number)
			}
		}
		q.place, q.number, q.also = q.also[0].place, q.also[0].number, q.also[1:]
	}
	if q.has(undo) && len(named) > 1 {
		q.meaning |= other // "remove the second one, keep the first one"
	}
	if q.has(undo) && q.has(take) {
		q.meaning &^= undo
		if takesOff.MatchString(text) { // "remove it and add the second one", but not "remove the first one and add a comb"
			q.meaning |= instead
		} else {
			q.meaning |= other
		}
	}
	if q.has(cart) && !q.has(ask|undo) && (len(q.words) > 0 || q.place > 0 || q.number > 0 || q.has(it|them|some)) {
		q.meaning |= take // "the second one into my cart, please"
	}
	if q.question && len(q.words) > 0 && q.place == 0 && q.has(it|them) {
		q.meaning |= ask // "can I wash it?"
	}
	return q
}

// inFront returns the words to look for that stand between a wish and a place.
func inFront(words []string) (strange []string) {
	for _, word := range slices.Backward(words) {
		m, known := meanings[word]
		if word == "-" || m&(take|please) != 0 || places[word] > 0 {
			break
		}
		if _, err := strconv.Atoi(word); !known && err != nil && numbers[word] == 0 {
			strange = append(strange, word)
		}
	}
	return strange
}

// praised says that nobody wants the one at i: "I want number 1, number 2 looks cheap".
func praised(words []string, i int) bool {
	from, to := i, i
	for from > 0 && words[from-1] != "-" {
		from--
	}
	for to < len(words) && words[to] != "-" {
		to++
	}
	var said meaning
	for _, word := range words[from:to] {
		said |= meanings[word]
	}
	return said&praise > 0 && said&(take|please|sorry|instead) == 0
}

// noPieces are the words before a number that is no number of pieces: "my cat is 3", "deliver it at 5".
var noPieces = []string{"is", "am", "are", "was", "at", "by", "on", "in", "for", "with", "from"}

// joins are the words between a place and the number that belongs to it: "the first one, 2 pieces", "the first ones x2".
var joins = []string{"-", "one", "ones", "pieces"}

// beside returns the words next to the one at i that the rules do not know.
func beside(words []string, i int) (names []string) {
	known := func(word string) bool { _, known := meanings[word]; return known || places[word] > 0 }
	if i > 0 && !known(words[i-1]) {
		names = append(names, words[i-1])
	}
	for _, word := range words[i+1:] {
		if known(word) {
			break
		}
		names = append(names, word)
	}
	return names
}

// number returns 2 for 2, two, 2nd and second.
func number(word string) int {
	n, _ := strconv.Atoi(word)
	return max(1, n, places[word], numbers[word])
}

// share says how many of the words to look for are in a text: 0 for none of them, 1 for all.
func (q question) share(text string, alike func(have, want string) bool) float64 {
	if len(q.words) == 0 {
		return 1
	}
	have, found := shop.Words(text), 0
	for _, word := range q.words {
		if slices.ContainsFunc(have, func(h string) bool { return alike(h, stem(word)) }) {
			found++
		}
	}
	return float64(found) / float64(len(q.words))
}

// same is for names. In a text the beginning of a word is enough: "feed" finds a feeder.
func same(have, want string) bool { return stem(have) == want }

// stem makes the same of "brush" and "brushes".
func stem(word string) string { return strings.TrimSuffix(strings.TrimSuffix(word, "s"), "e") }
