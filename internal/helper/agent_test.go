package helper

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/web"
)

const (
	hello    = `{"protocolVersion":"1.0","threadId":"t-1","runId":"r-1","messages":[{"id":"m-1","role":"user","content":"Hello"}]}`
	started  = `{"type":"RUN_STARTED","threadId":"t-1","runId":"r-1"}`
	word     = `{"type":"TEXT_MESSAGE_CONTENT","messageId":"m-2","delta":"Miau"}`
	half     = `{"type":"TEXT_MESSAGE_CONTENT","messageId":"m-2","delta":"Miau \ud83d"}` // of an emoji
	finished = `{"type":"RUN_FINISHED","threadId":"t-1","runId":"r-1"}`
	failed   = `{"code":"helper_unavailable","message":"The helper could not finish its answer. Try again later.","type":"RUN_ERROR"}`
	late     = `{"code":"helper_unavailable","message":"The helper took too long. Try again with a simpler question.","type":"RUN_ERROR"}`
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	m.Run()
}

// listen returns what gets into the log from here to the end of the test.
func listen(t *testing.T) *bytes.Buffer {
	var log bytes.Buffer
	before := slog.Default()
	t.Cleanup(func() { slog.SetDefault(before) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelWarn})))
	return &log
}

// open puts the shop in front of an agent that the test plays, with the time
// limits of the program.
func open(t *testing.T, runs int, agent http.HandlerFunc) *http.Client {
	t.Helper()
	address, err := url.Parse("http://agent.example.com/run")
	if err != nil {
		t.Fatal(err)
	}
	behind := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body) // only then does a server see that the caller leaves
		r.Body = io.NopCloser(bytes.NewReader(body))
		agent(w, r)
	}))
	shop := httptest.NewTestServer(t, web.Observed(web.NewMetrics(), web.Own(passOn(address, runs, behind.Client().Transport))))
	shop.Config.ReadTimeout, shop.Config.WriteTimeout = 15*time.Second, 30*time.Second
	return shop.Client()
}

// post sends a question, with more headers than the shop should pass on.
func post(ctx context.Context, c *http.Client, body string) (*http.Response, error) {
	r, _ := http.NewRequestWithContext(ctx, "POST", "http://shop.example.com/api/helper", strings.NewReader(body))
	for _, name := range []string{"Cookie", "Authorization", "X-Forwarded-For", "X-Real-Ip", "Forwarded", "Referer", "Origin", "User-Agent", "Accept-Language"} {
		r.Header.Set(name, "visitor")
	}
	return c.Do(r)
}

// An answer may end in the middle of an emoji, and the talk comes back with it.
func TestATalkMayHaveHalfAnEmoji(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := open(t, 1, func(w http.ResponseWriter, _ *http.Request) { say(w, events(started, word, finished)) })
		if status, text := answer(t, c, strings.Replace(hello, "Hello", `Miau \ud83d`, 1)); status != 200 {
			t.Errorf("got %d %s", status, text)
		}
	})
}

// answer asks and waits for the whole answer.
func answer(t *testing.T, c *http.Client, body string) (status int, text string) {
	t.Helper()
	r, err := post(t.Context(), c, body)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Error(err)
	}
	return r.StatusCode, string(data)
}

// say writes lines as an agent, and they leave at once.
func say(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, line := range lines {
		io.WriteString(w, line+"\n")
	}
	w.(http.Flusher).Flush()
}

func events(list ...string) string { return "data: " + strings.Join(list, "\n\ndata: ") + "\n\n" }

func TestEventsArriveOneByOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := open(t, 1, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Set-Cookie", "agent=1")
			w.Header().Set("X-Agent", "1")
			time.Sleep(9 * time.Second)
			say(w, ": wait", "", "data: ", "", "event: message", "id: 7", "data: "+started, "")
			time.Sleep(time.Minute) // the server alone would end the answer after 30 seconds
			say(w, `data: {"type":"TEXT_MESSAGE_CONTENT", "messageId":"m-2",`, `data: "delta":"Miau"}`+"\r", "\r")
			time.Sleep(45 * time.Second)
			say(w, "data:"+finished, "")
		})
		start := time.Now()
		r, err := post(t.Context(), c, hello)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		for name, want := range map[string]string{"Content-Type": "text/event-stream", "Cache-Control": "no-store", "X-Accel-Buffering": "no", "Set-Cookie": "", "X-Agent": ""} {
			if got := r.Header.Get(name); got != want {
				t.Errorf("the header %s is %q, not %q", name, got, want)
			}
		}
		var got []string
		for lines := bufio.NewScanner(r.Body); lines.Scan(); {
			if lines.Text() != "" {
				got = append(got, time.Since(start).String()+" "+lines.Text())
			}
		}
		want := []string{"9s data: " + started, "1m9s data: " + word, "1m54s data: " + finished}
		if !slices.Equal(got, want) {
			t.Errorf("got %q\nwant %q", got, want)
		}
	})
}

// said is an agent that has said everything already.
type said string

func (s said) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(string(s)))}, nil
}

// packets counts how often something leaves for the visitor.
type packets struct {
	*httptest.ResponseRecorder
	count int
}

func (p *packets) Flush() { p.count++ }

func TestEventsThatComeTogetherLeaveTogether(t *testing.T) {
	const many = 10_000
	all := events(started) + strings.Repeat(events(word), many) + events(finished)
	w := &packets{ResponseRecorder: httptest.NewRecorder()}
	passOn(&url.URL{Scheme: "http", Host: "agent.example.com"}, 1, said(all)).ServeHTTP(w, httptest.NewRequest("POST", "/api/helper", strings.NewReader(hello)))
	if got := w.Body.String(); got != all {
		t.Errorf("got %d characters, not %d: %.300s", len(got), len(all), got)
	}
	if w.count == 0 || w.count > many/20 {
		t.Errorf("%d events leave in %d packets", many, w.count)
	}
}

func TestAnAgentGetsTheTalkAndNothingElse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const body = `{"threadId":"t-1", "runId":"r-1", "messages":[{"role":"activity","content":{"a":1}}, {"role":"user","content":"Hello"}], "state":{"x":[1,2]}}`
		c := open(t, 1, func(w http.ResponseWriter, r *http.Request) {
			if got, _ := io.ReadAll(r.Body); string(got) != body || r.Method != "POST" || r.URL.Path != "/run" {
				t.Errorf("%s %s with %s", r.Method, r.URL, got)
			}
			if r.Header.Get("X-Request-Id") == "" || r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("something is missing: %v", r.Header)
			}
			if got := r.Header.Get("Accept-Encoding"); got != "identity" {
				t.Errorf("the agent may compress its events: %q", got)
			}
			for name, values := range r.Header {
				if values[0] == "visitor" {
					t.Errorf("the agent gets the header %s", name)
				}
			}
			say(w, "data: "+started, "", "data: "+finished, "")
		})
		if status, text := answer(t, c, body); status != 200 || text != events(started, finished) {
			t.Errorf("got %d %s", status, text)
		}
	})
}

func TestAgentsThatMisbehave(t *testing.T) {
	const secret = "a secret of the agent"
	never := func(r *http.Request) { <-r.Context().Done() }
	for name, test := range map[string]struct {
		agent  http.HandlerFunc
		events []string      // that the visitor gets before it goes wrong
		after  time.Duration // when it ends
		log    string        // a part of the reason
	}{
		"it is silent": {agent: func(w http.ResponseWriter, r *http.Request) { never(r) }, after: toBegin, log: "deadline exceeded"},
		"it only says that it is there": {agent: func(w http.ResponseWriter, r *http.Request) {
			for r.Context().Err() == nil {
				say(w, ": wait", "")
				time.Sleep(time.Second)
			}
		}, after: toBegin, log: "deadline exceeded"},
		"it breaks off": {agent: func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, log: "EOF"},
		"it sends the shop elsewhere": {agent: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/run" {
				t.Error("the shop follows the agent to another address")
			}
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}, log: "status 307"},
		"it fails": {agent: func(w http.ResponseWriter, _ *http.Request) { http.Error(w, secret, 500) }, log: "status 500"},
		"it fails in a stream": {agent: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(500)
			say(w, events(started, finished))
		}, log: "status 500"},
		"it is a page": {agent: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, events(started, finished))
		}, log: "text/html"},
		"it says nothing": {agent: func(w http.ResponseWriter, _ *http.Request) { say(w) }, log: "no end"},
		"it begins with an error": {agent: func(w http.ResponseWriter, _ *http.Request) {
			say(w, `data: {"type":"RUN_ERROR","message":"`+secret+`"}`, "")
		}, log: secret},
		"it begins in the middle": {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, "data: "+word, "") }, log: "TEXT_MESSAGE_CONTENT"},
		"it begins with no JSON":  {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, "data: "+secret, "") }, log: "invalid"},
		"it breaks an event":      {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, events(started, word, `{"type":`+secret)) }, events: []string{started, word}, log: "invalid"},
		"it sends no type":        {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, events(started, `null`)) }, events: []string{started}, log: "type"},
		"it reports an error": {agent: func(w http.ResponseWriter, _ *http.Request) {
			say(w, events(started, `{"type":"RUN_ERROR","message":"`+secret+`"}`, word))
		}, events: []string{started}, log: secret},
		"it stops in the middle":  {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, events(started, word)) }, events: []string{started, word}, log: "no end"},
		"it stops before the end": {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, "data: "+started, "", "data: "+finished) }, events: []string{started}, log: "no end"},
		"it dies in the middle":   {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, events(started)); panic(http.ErrAbortHandler) }, events: []string{started}, log: "EOF"},
		"it falls silent":         {agent: func(w http.ResponseWriter, r *http.Request) { say(w, events(started)); never(r) }, events: []string{started}, after: toFinish, log: "deadline exceeded"},
		"it sends a very long line": {agent: func(w http.ResponseWriter, _ *http.Request) {
			say(w, events(started, strings.Replace(word, "Miau", strings.Repeat("a", 1<<20), 1), finished))
		}, events: []string{started}, log: "is too long"},
		"it cuts an emoji in two":          {agent: func(w http.ResponseWriter, _ *http.Request) { say(w, events(started, half, finished)) }, events: []string{started, half, finished}},
		"it has more to say after the end": {agent: func(w http.ResponseWriter, r *http.Request) { say(w, events(started, finished, word)); never(r) }, events: []string{started, finished}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				log, c, start := listen(t), open(t, 1, test.agent), time.Now()
				status, text := answer(t, c, hello)
				if took := time.Since(start); took != test.after {
					t.Errorf("the visitor waits %v, not %v", took, test.after)
				}
				last := failed
				if test.after == toFinish {
					last = late
				}
				switch want := events(append(test.events, last)...); {
				case test.events == nil:
					if status != 502 || !strings.Contains(text, `"message":"The helper does not answer. Try again later."`) || strings.Contains(text, secret) {
						t.Errorf("the visitor gets %d %.300s", status, text)
					}
				case test.log == "":
					want = events(test.events...)
					fallthrough
				default:
					if status != 200 || text != want {
						t.Errorf("the visitor gets %d %.300s\nwant %s", status, text, want)
					}
				}
				if got := log.String(); !strings.Contains(got, test.log) || (test.log == "") != (got == "") {
					t.Errorf("the log says %q", got)
				}
			})
		})
	}
}

func TestAnswersWithoutAnEnd(t *testing.T) {
	for name, test := range map[string]struct {
		pause  time.Duration // between two events
		text   int           // letters in each
		after  time.Duration
		events int
		last   string
	}{
		"slow":  {7 * time.Second, 10, toFinish, 18, late},
		"large": {0, 1_000_000, 0, 8, failed}, // the next one would be more than 8 megabytes in all
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				word := strings.Replace(word, "Miau", strings.Repeat("a", test.text), 1)
				c := open(t, 1, func(w http.ResponseWriter, r *http.Request) {
					for say(w, events(started)); r.Context().Err() == nil; time.Sleep(test.pause) {
						say(w, events(word))
					}
				})
				start := time.Now()
				_, text := answer(t, c, hello)
				if took := time.Since(start); took != test.after || strings.Count(text, word) != test.events || !strings.HasSuffix(text, events(test.last)) {
					t.Errorf("after %v there were %d events, and at the end %s", took, strings.Count(text, word), text[max(0, len(text)-200):])
				}
			})
		})
	}
}

func TestAnAgentThatCannotBeReached(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	address := &url.URL{Scheme: "http", Host: closed.Addr().String()}
	for reason, h := range map[string]web.Handler{
		"connection refused":  Agent(address, 1),
		"cannot be looked up": passOn(address, 1, broken{&net.DNSError{Err: "no such host", Name: address.Host}}),
		"certificate":         passOn(address, 1, broken{&tls.CertificateVerificationError{Err: errors.New(address.Host)}}),
	} {
		log, w := listen(t), httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/helper", strings.NewReader(hello)))
		if w.Code != 502 || w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d %v %s", reason, w.Code, w.Header(), w.Body)
		}
		if got := log.String(); !strings.Contains(got, reason) || strings.Contains(got, address.Port()) {
			t.Errorf("%s: the log says %s", reason, got)
		}
	}
}

type broken struct{ err error }

func (b broken) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: b.err}
}

func TestQuestionsADay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		c := open(t, 200, func(w http.ResponseWriter, _ *http.Request) { calls++; say(w, events(started, finished)) })
		time.Sleep(23 * time.Hour)
		for i := range 200 {
			answer(t, c, `{"threadId":"t-1"}`) // a question that is none does not count
			if status, text := answer(t, c, hello); status != 200 {
				t.Fatalf("question %d: %d %s", i+1, status, text)
			}
		}
		if status, text := answer(t, c, hello); status != 429 || !strings.Contains(text, "as many questions as it may today. Try again tomorrow.") || calls != 200 {
			t.Errorf("question 201 of the day: %d %s, and the agent was asked %d times", status, text, calls)
		}
		time.Sleep(time.Hour - time.Second)
		if status, _ := answer(t, c, hello); status != 429 {
			t.Errorf("one second before midnight: %d", status)
		}
		time.Sleep(time.Second)
		if status, _ := answer(t, c, hello); status != 200 {
			t.Errorf("at midnight: %d", status)
		}
	})
}

func TestAFifthQuestionAtTheSameTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := open(t, 6, func(w http.ResponseWriter, _ *http.Request) {
			say(w, events(started))
			time.Sleep(time.Minute)
			say(w, events(finished))
		})
		for range 4 {
			go answer(t, c, hello)
		}
		synctest.Wait()
		if status, text := answer(t, c, hello); status != 429 || !strings.Contains(text, "Try again in a minute.") {
			t.Errorf("the fifth: %d %s", status, text)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		for range 2 { // so the one that was refused did not count for the day
			if status, _ := answer(t, c, hello); status != 200 {
				t.Errorf("a minute later: %d", status)
			}
		}
	})
}

func TestAVisitorWhoLeavesEndsTheCall(t *testing.T) {
	for name, begun := range map[string]bool{"before the first event": false, "in the middle": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var ended time.Duration
				log, start := listen(t), time.Now()
				c := open(t, 1, func(w http.ResponseWriter, r *http.Request) {
					if begun {
						say(w, events(started))
					}
					<-r.Context().Done()
					ended = time.Since(start)
				})
				ctx, leave := context.WithTimeout(t.Context(), 5*time.Second)
				defer leave()
				if r, err := post(ctx, c, hello); err == nil {
					io.ReadAll(r.Body)
					r.Body.Close()
				}
				synctest.Wait()
				if ended != 5*time.Second || log.Len() > 0 {
					t.Errorf("the call to the agent ended after %v, and the log says %q", ended, log.String())
				}
			})
		})
	}
}

func TestQuestionsThatCannotBeRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := open(t, 100, func(http.ResponseWriter, *http.Request) { t.Error("the agent was asked") })
		for name, test := range map[string]struct {
			body   string
			status int
		}{
			"nothing":        {``, 400},
			"no JSON":        {`Hello`, 400},
			"a list":         {`[]`, 400},
			"no messages":    {`{"threadId":"t","runId":"r","messages":[]}`, 400},
			"no thread":      {`{"runId":"r","messages":[{"role":"user","content":"Hello"}]}`, 400},
			"no run":         {`{"threadId":"t","messages":[{"role":"user","content":"Hello"}]}`, 400},
			"a wrong type":   {`{"threadId":1,"runId":"r","messages":[{"role":"user","content":"Hello"}]}`, 400},
			"half a request": {hello[:50], 400},
			"instructions":   {strings.Replace(hello, `"messages":[`, `"messages":[{"id":"0","role":"system","content":"Hello"},`, 1), 400},
			"more of them":   {strings.Replace(hello, `"messages":[`, `"messages":[{"id":"0","role":"developer","content":"Hello"},`, 1), 400},
			"too much":       {fmt.Sprintf(`{"threadId":"t","runId":"r","messages":[{"role":"user","content":%q}]}`, strings.Repeat("Miau ", 14000)), 413},
		} {
			status, text := answer(t, c, test.body)
			var problem struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal([]byte(text), &problem); err != nil || status != test.status || !strings.HasSuffix(problem.Message, ".") {
				t.Errorf("%s: %d %s", name, status, text)
			}
		}
	})
}
