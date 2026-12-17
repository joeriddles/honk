package main

import (
	"bytes"
	"errors"
	"testing"
)

// checkCredStore runs the contract of a credStore.
func checkCredStore(t *testing.T, s credStore) {
	t.Helper()
	if _, err := s.Load(); !errors.Is(err, errNoCreds) {
		t.Fatalf("Load on an empty store = %v", err)
	}
	if err := s.Delete(); err != nil {
		t.Fatalf("Delete on an empty store = %v", err)
	}
	first := []byte("-----BEGIN NATS USER JWT-----\nfirst\n")
	second := bytes.Repeat([]byte("line\n"), 300)
	for _, want := range [][]byte{first, second} {
		if err := s.Save(want); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Load(); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("Load after Save = %d bytes, %v; want %d bytes", len(got), err, len(want))
		}
	}
	if err := s.Delete(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(); !errors.Is(err, errNoCreds) {
		t.Fatalf("Load after Delete = %v", err)
	}
}

func TestMemStoreKeepsTheContract(t *testing.T) { checkCredStore(t, &memStore{}) }
