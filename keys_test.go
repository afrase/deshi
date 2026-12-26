package deshi

import (
	"errors"
	"testing"

	"github.com/afrase/deshi/internal/keys"
)

// Even the same account in the same folder may have independent key stores.
func TestIndependentKeyStores(t *testing.T) {
	b := newBakery(t, nil)
	memory := new(keys.Memory)
	other, err := newHarness(b.config, memory.Store())
	b.must(err)
	defer func() { b.must(other.Close(t.Context())) }()
	b.must(other.SetKey("work", []byte("oat")))
	all, err := b.Connections()
	b.must(err)

	// Both read through cold caches so a cached key cannot hide a broken store.
	read := func(m *keys.Memory) *Harness {
		t.Helper()
		h, err := newHarness(b.config, m.Store())
		b.must(err)
		return h
	}
	available := read(memory)
	defer func() { b.must(available.Close(t.Context())) }()
	unavailable := read(b.memory)
	defer func() { b.must(unavailable.Close(t.Context())) }()
	b.memory.Locked(t)
	blocked := make(chan error, 1)
	go func() {
		_, err := unavailable.connections.Key(t.Context(), all[0])
		blocked <- err
	}()
	key, err := available.connections.Key(t.Context(), all[0])
	if err != nil || string(key) != "oat" {
		t.Errorf("the independent store could not supply its key: %v", err)
	}
	if err := <-blocked; !errors.Is(err, keys.ErrLocked) {
		t.Errorf("reading the locked store gave %v", err)
	}
}

func TestSharedKeyStore(t *testing.T) {
	b := newBakery(t, nil)
	other, err := newHarness(b.config, b.memory.Store())
	b.must(err)
	defer func() { b.must(other.Close(t.Context())) }()
	all, err := other.Connections()
	b.must(err)
	key, err := other.connections.Key(t.Context(), all[0])
	if err != nil || string(key) != secret {
		t.Errorf("a fresh harness could not read the shared key: %v", err)
	}
}
