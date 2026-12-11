package server

import (
	"sync"
	"time"
)

type ttlEntry[V any] struct {
	value   V
	expires time.Time
}

type ttlStore[V any] struct {
	ttl     time.Duration
	mu      sync.Mutex
	entries map[string]ttlEntry[V]
}

func newTTLStore[V any](ttl time.Duration) *ttlStore[V] {
	return &ttlStore[V]{ttl: ttl, entries: make(map[string]ttlEntry[V])}
}

func (s *ttlStore[V]) put(key string, value V) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.entries {
		if now.After(e.expires) {
			delete(s.entries, k)
		}
	}
	s.entries[key] = ttlEntry[V]{value: value, expires: now.Add(s.ttl)}
}

func (s *ttlStore[V]) get(key string) (V, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveLocked(key)
}

func (s *ttlStore[V]) take(key string) (V, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.liveLocked(key)
	delete(s.entries, key)
	return v, ok
}

// deleteIf drops every entry drop says to.
func (s *ttlStore[V]) deleteIf(drop func(V) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.entries {
		if drop(e.value) {
			delete(s.entries, k)
		}
	}
}

func (s *ttlStore[V]) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

func (s *ttlStore[V]) liveLocked(key string) (V, bool) {
	e, ok := s.entries[key]
	if !ok || time.Now().After(e.expires) {
		var zero V
		return zero, false
	}
	return e.value, true
}
