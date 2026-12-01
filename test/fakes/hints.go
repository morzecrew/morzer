package fakes

import (
	"context"
	"net"
	"slices"
	"sync"
)

// Hints is a scriptable sync hint resolver (#482). Err, while set, fails
// every read.
type Hints struct {
	mu     sync.Mutex
	values map[string][]string
	reads  int
	Err    error
}

// NewHints is a resolver that knows no name.
func NewHints() *Hints { return &Hints{values: map[string][]string{}} }

// Set makes name hold values.
func (h *Hints) Set(name string, values ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.values[name] = slices.Clone(values)
}

// Reads is how many lookups were made.
func (h *Hints) Reads() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads
}

// LookupTXT answers what Set gave name, or not found.
func (h *Hints) LookupTXT(_ context.Context, name string) ([]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reads++
	if h.Err != nil {
		return nil, h.Err
	}
	values, ok := h.values[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return slices.Clone(values), nil
}
