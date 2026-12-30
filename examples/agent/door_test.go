package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// knock is a question to the door.
const knock = `{"model":"m-1","a":"Miau"}`

// The agent has no key here and does not know where the model is.
func TestAModelBehindTheDoor(t *testing.T) {
	s := newScene(t, func(n int, r request) (int, string) {
		return 200, []string{wants("create_checkout", brush), says("Here is your list.")}[n]
	})
	log, door := listen(t), httptest.NewTestServer(t, s.agent.model.door())
	s.agent.model = model{"http://door:8090", "m-1", "", door.Client()}
	text, end := read(t, s.ask("a brush, please"))
	if !strings.HasPrefix(text, "Here is your list.\nhttp://localhost:8080/api/checkout/a_") || end != "success" || len(s.asked) != 2 {
		t.Errorf("%s after %d questions: %q", end, len(s.asked), text)
	}
	if strings.Contains(log.String(), "WARN") {
		t.Errorf("the log says %s", log)
	}
	s.agent.model.name = "" // there is a door, but no model behind it
	if text, _ := read(t, s.ask("a brush, please")); !strings.HasPrefix(text, "I found this:") || len(s.asked) != 2 {
		t.Errorf("without a model after %d questions: %q", len(s.asked), text)
	}
}

func TestWhatGoesThroughTheDoor(t *testing.T) {
	for name, test := range map[string]struct {
		method, target, body string
		header               http.Header
		key                  string // that the door has
		status               int
		log                  string
	}{
		"a question":               {"POST", "/chat/completions", knock, nil, "k-secret", 429, "status=429"},
		"for a model without key":  {"POST", "/chat/completions", knock, nil, "", 429, "status=429"},
		"with more than it needs":  {"POST", "/chat/completions?a=1", knock, http.Header{"Authorization": {"Bearer mine"}, "Cookie": {"a=1"}, "X-Mine": {"1"}, "Content-Type": {"text/plain"}}, "", 429, "status=429"},
		"a picture":                {"POST", "/chat/completions", knock + strings.Repeat(" ", 8<<20-len(knock)), nil, "k-secret", 429, "status=429"},
		"a film":                   {"POST", "/chat/completions", knock + strings.Repeat(" ", 8<<20-len(knock)+1), nil, "k-secret", 413, ""},
		"for another model":        {"POST", "/chat/completions", `{"model":"m-2","a":"Miau"}`, nil, "k-secret", 403, "MODEL_NAME"},
		"for almost this model":    {"POST", "/chat/completions", `{"model":"M-1","a":"Miau"}`, nil, "k-secret", 403, "MODEL_NAME"},
		"for two models":           {"POST", "/chat/completions", `{"model":"m-1","Model":"m-2","a":"Miau"}`, nil, "k-secret", 403, "MODEL_NAME"},
		"for a list of models":     {"POST", "/chat/completions", `{"model":"m-1","models":["m-2"],"a":"Miau"}`, nil, "k-secret", 403, "MODEL_NAME"},
		"for one model or another": {"POST", "/chat/completions", `{"model":"m-1","fallbacks":["m-2"],"a":"Miau"}`, nil, "k-secret", 403, "MODEL_NAME"},
		"for no model":             {"POST", "/chat/completions", `{"_model":"m-1","a":"Miau"}`, nil, "k-secret", 403, "MODEL_NAME"},
		"no JSON":                  {"POST", "/chat/completions", "Miau", nil, "k-secret", 400, "no JSON"},
		"with half an emoji":       {"POST", "/chat/completions", `{"model":"m-1","a":"Miau \ud83d"}`, nil, "k-secret", 429, "status=429"},
		"from a page":              {"POST", "/chat/completions", knock, http.Header{"Origin": {"http://localhost:8090"}}, "k-secret", 403, ""},
		"the list of models":       {"GET", "/models", "", nil, "k-secret", 404, ""},
		"something else":           {"POST", "/files", knock, nil, "k-secret", 404, ""},
		"the path of the model":    {"POST", "/v1/chat/completions", knock, nil, "k-secret", 404, ""},
		"another method":           {"GET", "/chat/completions", "", nil, "k-secret", 405, ""},
	} {
		t.Run(name, func(t *testing.T) {
			log, asked := listen(t), 0
			mind := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked++
				body, _ := io.ReadAll(r.Body)
				if string(body) != test.body || int(r.ContentLength) != len(body) || r.Method != "POST" || r.Host != "model.example.com" || r.RequestURI != "/v1/chat/completions" {
					t.Errorf("the model gets %s %s%s with %d bytes", r.Method, r.Host, r.RequestURI, len(body))
				}
				want := map[string]string{"Content-Type": "application/json", "Content-Length": r.Header.Get("Content-Length"), "Accept-Encoding": "gzip", "User-Agent": "Go-http-client/1.1"}
				if test.key != "" {
					want["Authorization"] = "Bearer k-secret"
				}
				for name := range r.Header {
					if got := strings.Join(r.Header.Values(name), ","); got != want[name] {
						t.Errorf("the model gets %s: %s", name, got)
					}
				}
				if r.Header.Get("Authorization") != want["Authorization"] {
					t.Error("the model gets no key")
				}
				w.Header().Set("Content-Type", "application/problem+json")
				w.Header().Set("Set-Cookie", "a=1")
				w.WriteHeader(429)
				io.WriteString(w, `{"error": "Not now."}`)
			}))
			w, r := httptest.NewRecorder(), httptest.NewRequest(test.method, test.target, strings.NewReader(test.body))
			maps.Copy(r.Header, test.header)
			model{"http://model.example.com/v1", "m-1", test.key, mind.Client()}.door().ServeHTTP(w, r)
			if w.Code != test.status || asked > 1 || (asked == 1) != (test.status == 429) {
				t.Errorf("%d %s, and the model was asked %d times", w.Code, w.Body, asked)
			}
			if got := log.String(); !strings.Contains(got, test.log) || (got == "") != (test.log == "") || strings.Contains(got, "k-secret") || strings.Contains(got, "Miau") {
				t.Errorf("the log says %s", got)
			}
			if test.status == 429 && (w.Body.String() != `{"error": "Not now."}` || w.Header().Get("Content-Type") != "application/problem+json" || len(w.Header()) != 1) {
				t.Errorf("the agent gets %v and %s", w.Header(), w.Body)
			}
		})
	}
}

// An answer can be a stream. Each piece has to be there before the next one is
// written, and if the model breaks off, the agent has to see it.
func TestAStreamThroughTheDoor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log, next := listen(t), make(chan bool)
		mind := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			for range 2 {
				io.WriteString(w, "data: {}\n\n")
				w.(http.Flusher).Flush()
				<-next
			}
			panic(http.ErrAbortHandler)
		}))
		door := httptest.NewTestServer(t, model{"http://model.example.com/v1", "m-1", "", mind.Client()}.door())
		res, err := door.Client().Post("http://door:8090/chat/completions", "application/json", strings.NewReader(knock))
		if err != nil || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatal(res, err)
		}
		defer res.Body.Close()
		for range 2 {
			piece := make([]byte, 100)
			if n, err := res.Body.Read(piece); err != nil || string(piece[:n]) != "data: {}\n\n" {
				t.Errorf("%q (%v)", piece[:n], err)
			}
			next <- true
		}
		if rest, err := io.ReadAll(res.Body); err == nil {
			t.Errorf("it looks like a whole answer, and ends with %q", rest)
		}
		if synctest.Wait(); !strings.Contains(log.String(), "the model does not answer") {
			t.Errorf("the log says %s", log)
		}
	})
}

func TestADoorWithoutAnAnswer(t *testing.T) {
	log, w := listen(t), httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/chat/completions", strings.NewReader(knock))
	model{"http://model.example.com/v1", "m-1", "k-secret", &http.Client{Transport: nowhere{}}}.door().ServeHTTP(w, r)
	if w.Code != 502 || strings.TrimSpace(w.Body.String()) != noModel {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if got := log.String(); !strings.Contains(got, "no such host") || strings.Contains(got, "k-secret") || strings.Contains(got, "example.com") {
		t.Errorf("the log says %s", got)
	}

	// When the agent leaves, nobody waits for the model any longer.
	synctest.Test(t, func(t *testing.T) {
		log, start := listen(t), time.Now()
		mind := httptest.NewTestServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			io.ReadAll(r.Body)
			<-r.Context().Done()
		}))
		ctx, hangUp := context.WithTimeout(t.Context(), time.Second)
		defer hangUp()
		r := httptest.NewRequestWithContext(ctx, "POST", "/chat/completions", strings.NewReader(knock))
		model{"http://model.example.com/v1", "m-1", "", mind.Client()}.door().ServeHTTP(httptest.NewRecorder(), r)
		if took := time.Since(start); took != time.Second || log.Len() > 0 {
			t.Errorf("it went on for %v and wrote %s", took, log)
		}
	})
}

func TestTheSettings(t *testing.T) {
	const both = "Set both MODEL_URL and MODEL_NAME, or neither."
	mind := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.RequestURI, "/old/") {
			w.Header().Set("Location", "/new")
			w.WriteHeader(http.StatusPermanentRedirect)
		}
		io.WriteString(w, r.RequestURI)
	}))
	defer mind.Close()
	settings := map[string]string{"MUSHOP_MCP": mind.URL} // so that no test finds a shop on this machine
	for name, test := range map[string]struct {
		role, address, model string
		answer               string // to a question, or why it does not start
	}{
		"an agent":                         {"agent", "", "", noShop},
		"an agent with a model":            {"agent", mind.URL, "m-1", noShop},
		"an agent at a door without model": {"agent", "http://door:8090", "", noShop},
		"an agent without an address":      {"agent", "", "m-1", both},
		"a door":                           {"door", mind.URL + "/v1/", "m-1", "/v1/chat/completions"},
		"a door to a model that has moved": {"door", mind.URL + "/old", "m-1", "/old/chat/completions"},
		"a door without a model":           {"door", "", "", "There is no model."},
		"a door without an address":        {"door", "", "m-1", both},
		"a door without a name":            {"door", mind.URL, "", both},
		"an address with a quotation mark": {"door", `"https://model.example.com/v1"`, "m-1", "without a quotation mark"},
		"an address with https":            {"agent", "https://model.example.com/v1", "m-1", noShop},
		"an address of another kind":       {"agent", "httpx://model.example.com/v1", "m-1", "has to begin with http:// or https://"},
		"an argument that does not exist":  {"window", "", "", `The only argument is "door".`},
	} {
		listen(t)
		settings["MODEL_URL"], settings["MODEL_NAME"] = test.address, test.model
		answer := ""
		if handler, err := start(test.role, func(name string) string { return settings[name] }); err != nil {
			answer = err.Error()
		} else {
			w := httptest.NewRecorder()
			path, body := "/", question("Hello")
			if test.role == "door" {
				path, body = "/chat/completions", knock
			}
			handler.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
			answer = w.Body.String()
		}
		if !strings.Contains(answer, test.answer) {
			t.Errorf("%s: %s", name, answer)
		}
	}
}

// The model has a minute for each reply. The shop waits two for a whole answer, so
// the door does not have to wait longer, and a shorter time would cut answers off.
func TestHowLongBothWait(t *testing.T) {
	before := http.DefaultTransport
	http.DefaultTransport = silence{}
	defer func() { http.DefaultTransport = before }()
	for role, test := range map[string]struct {
		path, body string
		want       time.Duration
	}{
		"agent": {"/", question("Hello"), time.Minute},
		"door":  {"/chat/completions", knock, 2 * time.Minute},
	} {
		synctest.Test(t, func(t *testing.T) {
			listen(t)
			handler, err := start(role, func(name string) string {
				return map[string]string{"MODEL_URL": "http://model.example.com/v1", "MODEL_NAME": "m-1"}[name]
			})
			if err != nil {
				t.Fatal(err)
			}
			start, w := time.Now(), httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest("POST", test.path, strings.NewReader(test.body)))
			if took := time.Since(start); took != test.want || !strings.Contains(w.Body.String(), noModel) {
				t.Errorf("the %s says after %v: %s", role, took, w.Body)
			}
		})
	}
}

// silence is a model that never answers, beside a shop that does.
type silence struct{}

func (silence) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/api/ucp/mcp" {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"result":{"tools":[]}}`))}, nil
	}
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// Without a setting, only this machine reaches the program. Its first line has the
// address, also if something else has the port.
func TestWhereItListens(t *testing.T) {
	first, end := launch(t, nil)
	end()
	if !strings.Contains(first, "127.0.0.1:8090") && !strings.Contains(first, "[::1]:8090") {
		t.Errorf("it wants to listen elsewhere: %s", first)
	}
}

// TestMain makes the tests the program itself, for launch. Whatever ends the tests
// ends the input of this program, and that ends the program.
func TestMain(m *testing.M) {
	if os.Getenv("THE_PROGRAM") == "" {
		os.Exit(m.Run())
	}
	go func() {
		io.Copy(io.Discard, os.Stdin)
		os.Exit(1)
	}()
	main()
}

// launch starts the program. It returns the first line of the log, and a function that
// ends the program and returns the rest.
func launch(t *testing.T, settings []string, args ...string) (first string, end func() string) {
	program := exec.Command(os.Args[0], args...)
	program.Env = append(settings, "THE_PROGRAM=1")
	input, err := program.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := program.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	log := bufio.NewReader(pipe)
	first, _ = log.ReadString('\n')
	return first, func() string {
		input.Close()
		rest, _ := io.ReadAll(log)
		program.Wait()
		return string(rest)
	}
}

// The program, as a container starts it. The first answer of its model is longer than
// it says, and the second one has a broken header. Go writes both into its log or into
// an error, but the log of the program must have no piece of an answer in it.
func TestTheProgram(t *testing.T) {
	var asked atomic.Int32
	mind := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := asked.Add(1)
		connection, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		answer := []string{"Content-Length: 2\r\n\r\n{} Miau, %s", "Miau, %s\r\n\r\n{}"}[(n-1)%2]
		fmt.Fprintf(connection, "HTTP/1.1 200 OK\r\n"+answer, r.Header.Get("Authorization"))
	}))
	defer mind.Close()
	for role, args := range map[string][]string{"agent": nil, "door": {"door"}} {
		first, end := launch(t, []string{"AGENT_LISTEN=127.0.0.1:0", "MODEL_URL=" + mind.URL, "MODEL_NAME=m-1", "MODEL_KEY=k-secret\n"}, args...)
		at := regexp.MustCompile(`"the ` + role + ` is ready" address=(\S+) model=m-1\n$`).FindStringSubmatch(first)
		if at == nil {
			t.Fatalf("the log of the %s begins with %s", role, first)
		}
		// The second question can go into the connection that the first answer has spoiled,
		// and never arrive. So there are more.
		for range 10 {
			if res, err := http.Post("http://"+at[1]+"/chat/completions", "application/json", strings.NewReader(knock)); err != nil {
				t.Error(err)
			} else {
				res.Body.Close()
			}
			if role == "agent" || asked.Load() == 2 {
				break
			}
		}
		if got := end(); strings.Contains(got, "Miau") || strings.Contains(got, "k-secret") || strings.Contains(got, "the model does not answer") != (role == "door") {
			t.Errorf("the log of the %s goes on with %s", role, got)
		}
	}
	if n := asked.Load(); n != 2 {
		t.Errorf("the model was asked %d times", n)
	}
}
