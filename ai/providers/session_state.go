package providers

import (
	"container/list"
	"sync"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/ai"
)

// maxSessionStates bounds what a provider keeps per session for callers that
// never call ai.CleanupSessionResources, such as a server with a session per
// conversation. A dropped session only pays one more request that is rejected
// or sent in full.
const maxSessionStates = 10_000

// sessionStates is per-session provider state, the least recently set session
// dropped first. A session is freed by ai.CleanupSessionResources.
type sessionStates[V any] struct {
	mu      sync.Mutex
	max     int
	order   *list.List // of sessionState[V], oldest first
	entries map[string]*list.Element
}

type sessionState[V any] struct {
	id    string
	value V
}

func newSessionStates[V any]() *sessionStates[V] {
	s := &sessionStates[V]{max: maxSessionStates, order: list.New(), entries: map[string]*list.Element{}}
	ai.RegisterSessionResourceCleanup(func(sessionID string) {
		if sessionID != "" {
			s.take(sessionID, nil)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.order.Init()
		clear(s.entries)
	})
	return s
}

func (s *sessionStates[V]) get(id string) (value V, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[id]; e != nil {
		return e.Value.(sessionState[V]).value, true
	}
	return value, false
}

func (s *sessionStates[V]) set(id string, value V) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remove(id)
	s.entries[id] = s.order.PushBack(sessionState[V]{id, value})
	if s.order.Len() > s.max {
		s.remove(s.order.Front().Value.(sessionState[V]).id)
	}
}

// take removes a session's state and reports whether it did: only when there is
// one, and matches, if given, accepts it.
func (s *sessionStates[V]) take(id string, matches func(V) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[id]
	if e == nil || matches != nil && !matches(e.Value.(sessionState[V]).value) {
		return false
	}
	s.remove(id)
	return true
}

func (s *sessionStates[V]) remove(id string) {
	if e := s.entries[id]; e != nil {
		s.order.Remove(e)
		delete(s.entries, id)
	}
}

// sessionsOverStrictToolLimits are the sessions whose strict tools Claude
// rejected for exceeding its limits (pi strict-tool-limits.ts, 45344bd3a).
// Their later requests send "prefer" tools non-strict right away: the tool set
// rarely changes between turns, so trying strict again would only repeat the
// rejection, and switching back later would miss the prompt cache.
var sessionsOverStrictToolLimits = newSessionStates[struct{}]()
