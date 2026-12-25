package web

import (
	"sync"
	"time"
)

// Budget limits how often something happens, for all callers together. Behind a
// proxy they all have the same address, so the shop cannot tell them apart.
type Budget struct {
	most  float64
	every time.Duration

	mu   sync.Mutex
	left float64
	at   time.Time
}

// NewBudget allows a number of things at once, and one more after each period.
func NewBudget(most int, every time.Duration) *Budget {
	return &Budget{most: float64(most), every: every, left: float64(most), at: time.Now()}
}

// Take reports whether one more is allowed now.
func (b *Budget) Take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	b.left = min(b.most, b.left+float64(now.Sub(b.at))/float64(b.every))
	b.at = now
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}
