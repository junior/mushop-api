package web

import (
	"bytes"
	"fmt"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Metrics counts what the shop does and writes it in the text format of
// Prometheus. Names and labels are fixed in the code, never taken from a
// request, so nobody can make the list grow.
type Metrics struct {
	mu       sync.Mutex
	counters map[string]map[string]float64 // name -> labels -> value
	times    map[string]*histogram         // labels -> durations
}

type histogram struct {
	buckets [len(limits)]uint64
	count   uint64
	sum     float64
}

// limits are the upper ends of the buckets, in seconds.
var limits = [...]float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

var help = map[string]string{
	"mushop_requests_total":      "Requests by route, method and status.",
	"mushop_service_calls_total": "Calls to the services behind the shop, by part and result.",
	"mushop_agent_calls_total":   "Calls by agents, by operation, protocol and result.",
}

// NewMetrics returns empty counters.
func NewMetrics() *Metrics {
	return &Metrics{counters: map[string]map[string]float64{}, times: map[string]*histogram{}}
}

// Count adds one. Labels come in pairs of name and value.
func (m *Metrics) Count(name string, labels ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.counters[name] == nil {
		m.counters[name] = map[string]float64{}
	}
	m.counters[name][write(labels)]++
}

// Observe stores how long a request took.
func (m *Metrics) Observe(took time.Duration, labels ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := write(labels)
	h := m.times[key]
	if h == nil {
		h = &histogram{}
		m.times[key] = h
	}
	s := took.Seconds()
	h.count++
	h.sum += s
	for i, limit := range limits {
		if s <= limit {
			h.buckets[i]++
		}
	}
}

func write(labels []string) string {
	var parts []string
	for i := 0; i+1 < len(labels); i += 2 {
		parts = append(parts, labels[i]+"="+strconv.Quote(labels[i+1]))
	}
	return strings.Join(parts, ",")
}

// ServeHTTP answers a scrape.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Write(m.text()) // without the lock, because every request needs it
}

func (m *Metrics) text() []byte {
	w := &bytes.Buffer{}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(m.counters)) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", name, help[name], name)
		for _, labels := range slices.Sorted(maps.Keys(m.counters[name])) {
			fmt.Fprintf(w, "%s{%s} %v\n", name, labels, m.counters[name][labels])
		}
	}
	const name = "mushop_request_duration_seconds"
	fmt.Fprintf(w, "# HELP %s How long requests took, by route.\n# TYPE %s histogram\n", name, name)
	for _, labels := range slices.Sorted(maps.Keys(m.times)) {
		h := m.times[labels]
		for i, limit := range limits {
			fmt.Fprintf(w, "%s_bucket{%s,le=\"%v\"} %d\n", name, labels, limit, h.buckets[i])
		}
		fmt.Fprintf(w, "%s_bucket{%s,le=\"+Inf\"} %d\n%s_sum{%s} %v\n%s_count{%s} %d\n", name, labels, h.count, name, labels, h.sum, name, labels, h.count)
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	fmt.Fprintf(w, "# HELP go_goroutines Goroutines that exist.\n# TYPE go_goroutines gauge\ngo_goroutines %d\n", runtime.NumGoroutine())
	fmt.Fprintf(w, "# HELP go_memstats_heap_inuse_bytes Memory of the heap that is in use.\n# TYPE go_memstats_heap_inuse_bytes gauge\ngo_memstats_heap_inuse_bytes %d\n", memory.HeapInuse)
	return w.Bytes()
}
