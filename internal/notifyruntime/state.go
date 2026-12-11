// Package notifyruntime owns notification rate-limit state shared by delivery components.
package notifyruntime

import (
	"errors"
	"sync"
	"time"

	"github.com/Autumn-27/artex/config"
)

type State struct {
	mu      sync.Mutex
	buckets map[int64]*bucket
}
type bucket struct {
	tokens   float64
	lastFill time.Time
}

// TakeTokens consumes at most want tokens; channel buckets refill independently.
// The caller supplies a positive rate and request budget.
func (s *State) TakeTokens(channelID int64, ratePerMin, want int, now time.Time) int {
	if want <= 0 || ratePerMin <= 0 {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buckets == nil {
		s.buckets = make(map[int64]*bucket)
	}
	b := s.buckets[channelID]
	if b == nil {
		b = &bucket{tokens: float64(ratePerMin), lastFill: now}
		s.buckets[channelID] = b
	}
	// 按经过的真实时间补充，速率是 ratePerMin/60 每秒。
	if elapsed := now.Sub(b.lastFill).Seconds(); elapsed > 0 {
		b.tokens = min(float64(ratePerMin), b.tokens+elapsed*float64(ratePerMin)/60)
		b.lastFill = now
	}
	// 加一个极小 epsilon 再取整：令牌数是浮点累加出来的，分两次补满时
	// 0.5 + 0.5 可能得到 0.9999999999，直接 int() 会被截成 0——
	// 数学上已满的桶却取不出令牌。1e-9 远小于一个令牌，不会放过真正的欠额。
	take := min(int(b.tokens+1e-9), want)
	if take <= 0 {
		return 0
	}
	b.tokens -= float64(take)
	return take
}

var states sync.Map

// Register publishes one runtime for an initialized application owner. Constructors
// only Get it; they never replace state or start another background worker.
func Register(cfg *config.Config) (func(), error) {
	value := &State{}
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("notification runtime ID is required")
	}
	id := cfg.RuntimeID
	if _, loaded := states.LoadOrStore(id, value); loaded {
		return nil, errors.New("notification runtime is already registered")
	}
	return func() { states.CompareAndDelete(id, value) }, nil
}
func Get(cfg *config.Config) (*State, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("notification runtime ID is required")
	}
	value, ok := states.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("notification runtime is not initialized")
	}
	return value.(*State), nil
}
