// Package bounded has a map that cannot grow without end. The shop keeps its
// sample data in memory, and everything in it was typed in by a stranger.
package bounded

import (
	"container/list"
	"sync"
	"time"
)

// Map keeps at most a set number of entries, each until a set time has passed
// since its last use. When it is full, the entry that was unused the longest
// makes room. It is safe for use by several goroutines.
type Map[V any] struct {
	max  int
	life time.Duration

	mu      sync.Mutex
	entries map[string]*list.Element
	order   *list.List // the entry used last is at the front
}

type entry[V any] struct {
	key   string
	value V
	used  time.Time
}

// New returns an empty map for max entries that live for the given time after
// their last use.
func New[V any](max int, life time.Duration) *Map[V] {
	return &Map[V]{max: max, life: life, entries: map[string]*list.Element{}, order: list.New()}
}

// Get returns the value stored under key and counts as a use.
func (m *Map[V]) Get(key string) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.get(key)
}

// Put stores value under key.
func (m *Map[V]) Put(key string, value V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.put(key, value)
}

// Delete removes key. It does nothing when there is no such entry.
func (m *Map[V]) Delete(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[key]; ok {
		m.remove(e)
	}
}

// Change calls f with the value stored under key, or with the zero value and
// false. It stores what f returns, unless f returns an error. Nothing else can
// use the map in the meantime, so f must be quick and must not use it either.
func (m *Map[V]) Change(key string, f func(value V, found bool) (V, error)) (V, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, found := m.get(key)
	value, err := f(old, found)
	if err != nil {
		return old, err
	}
	m.put(key, value)
	return value, nil
}

// Find returns the values that match. It does not count as a use.
func (m *Map[V]) Find(match func(V) bool) []V {
	m.mu.Lock()
	defer m.mu.Unlock()
	var found []V
	for e := m.order.Front(); e != nil; e = e.Next() {
		if it := e.Value.(*entry[V]); !m.expired(it) && match(it.value) {
			found = append(found, it.value)
		}
	}
	return found
}

func (m *Map[V]) get(key string) (V, bool) {
	var none V
	e, ok := m.entries[key]
	if !ok {
		return none, false
	}
	it := e.Value.(*entry[V])
	if m.expired(it) {
		m.remove(e)
		return none, false
	}
	it.used = time.Now()
	m.order.MoveToFront(e)
	return it.value, true
}

func (m *Map[V]) put(key string, value V) {
	if e, ok := m.entries[key]; ok {
		it := e.Value.(*entry[V])
		it.value, it.used = value, time.Now()
		m.order.MoveToFront(e)
		return
	}
	// The entries at the back were unused the longest, so expired ones are there.
	for last := m.order.Back(); last != nil; last = m.order.Back() {
		if len(m.entries) < m.max && !m.expired(last.Value.(*entry[V])) {
			break
		}
		m.remove(last)
	}
	m.entries[key] = m.order.PushFront(&entry[V]{key: key, value: value, used: time.Now()})
}

func (m *Map[V]) expired(it *entry[V]) bool { return time.Since(it.used) >= m.life }

func (m *Map[V]) remove(e *list.Element) {
	delete(m.entries, e.Value.(*entry[V]).key)
	m.order.Remove(e)
}
