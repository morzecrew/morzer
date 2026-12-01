package fakes

import (
	"context"
	"net"
	"slices"
	"sync"

	"github.com/morzecrew/morzer/internal/ports"
)

// Hints is a scriptable sync hint resolver (#482). Err, while set, fails
// every read.
type Hints struct {
	mu     sync.Mutex
	values map[string][]string
	reads  int
	via    ports.HintLookup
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

// Via is how the last lookup was asked to read.
func (h *Hints) Via() ports.HintLookup {
	h.mu.Lock()
	defer h.mu.Unlock()
	via := h.via
	via.Proxies = slices.Clone(via.Proxies)
	return via
}

// LookupTXT answers what Set gave name, or not found.
func (h *Hints) LookupTXT(_ context.Context, name string, via ports.HintLookup) ([]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reads++
	h.via = via
	h.via.Proxies = slices.Clone(via.Proxies)
	if h.Err != nil {
		return nil, h.Err
	}
	values, ok := h.values[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return slices.Clone(values), nil
}
