package bounded

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestFullMapDropsTheEntryUnusedTheLongest(t *testing.T) {
	m := New[int](2, time.Hour)
	m.Put("a", 1)
	m.Put("b", 2)
	m.Get("a")
	m.Put("c", 3)
	if _, ok := m.Get("b"); ok {
		t.Error("b is still there, although it was unused the longest")
	}
	for _, key := range []string{"a", "c"} {
		if _, ok := m.Get(key); !ok {
			t.Errorf("%s is gone", key)
		}
	}
	if len(m.entries) != 2 {
		t.Errorf("the map holds %d entries, not 2", len(m.entries))
	}
	m.Put("a", 4) // a change is a use, too
	m.Put("d", 5)
	if v, _ := m.Get("a"); v != 4 {
		t.Errorf("a is %d", v)
	}
	m.Delete("a")
	m.Delete("a")
	if _, ok := m.Get("a"); ok || len(m.entries) != 1 {
		t.Errorf("a is still there, or something else is gone: %d entries", len(m.entries))
	}
}

func TestEntriesEndAfterTheirLastUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New[int](10, time.Minute)
		m.Put("used", 1)
		m.Put("unused", 2)
		m.Put("changed", 3)
		time.Sleep(40 * time.Second)
		m.Get("used")
		m.Put("changed", 4)
		time.Sleep(40 * time.Second)
		if found := m.Find(func(int) bool { return true }); !slices.Equal(found, []int{4, 1}) {
			t.Errorf("80 seconds later there are %v", found)
		}
		for key, want := range map[string]bool{"used": true, "changed": true, "unused": false} {
			if _, ok := m.Get(key); ok != want {
				t.Errorf("%s: %v", key, ok)
			}
		}
	})
}

func TestExpiredEntriesMakeRoomWithoutBeingAskedFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New[int](1000, time.Minute)
		for i := range 500 {
			m.Put(fmt.Sprint(i), i)
		}
		time.Sleep(2 * time.Minute)
		m.Put("new", 1)
		if len(m.entries) != 1 {
			t.Errorf("the map still holds %d entries", len(m.entries))
		}
	})
}

func TestChangeStoresNothingAfterAnError(t *testing.T) {
	m := New[int](10, time.Hour)
	m.Put("a", 1)
	refused := errors.New("refused")
	if _, err := m.Change("a", func(v int, found bool) (int, error) { return v + 1, refused }); err != refused {
		t.Errorf("got %v", err)
	}
	if v, _ := m.Get("a"); v != 1 {
		t.Errorf("a is %d after a refused change", v)
	}
}

func TestChangeLosesNothingWhenManyWriteAtOnce(t *testing.T) {
	m := New[int](10, time.Hour)
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() { m.Change("a", func(v int, _ bool) (int, error) { return v + 1, nil }) })
	}
	wg.Wait()
	if v, _ := m.Get("a"); v != 100 {
		t.Errorf("100 changes gave %d", v)
	}
}
