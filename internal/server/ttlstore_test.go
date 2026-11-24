package server

import (
	"testing"
	"time"
)

func TestTTLStoreExpiresAndPrunesOnWrite(t *testing.T) {
	t.Parallel()
	s := newTTLStore[string](20 * time.Millisecond)
	s.put("old", "a")
	if v, ok := s.get("old"); !ok || v != "a" {
		t.Fatalf("get before expiry = %q, %v", v, ok)
	}

	time.Sleep(40 * time.Millisecond)
	if _, ok := s.get("old"); ok {
		t.Fatal("an expired entry was still returned")
	}
	s.put("new", "b")
	if n := s.len(); n != 1 {
		t.Fatalf("store holds %d entries after a write past expiry, want 1", n)
	}
}

func TestTTLStoreTakeIsSingleUse(t *testing.T) {
	t.Parallel()
	s := newTTLStore[string](time.Minute)
	s.put("k", "v")
	if v, ok := s.take("k"); !ok || v != "v" {
		t.Fatalf("first take = %q, %v", v, ok)
	}
	if _, ok := s.take("k"); ok {
		t.Fatal("a taken entry could be taken again")
	}
}
