package fakes_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// What Set was given is what is read back, whatever its caller does next.
func TestHintsKeepsItsOwnCopy(t *testing.T) {
	h := fakes.NewHints()
	values := []string{"serial=1"}
	h.Set("_hint.example.org", values...)
	values[0] = "changed"
	got, err := h.LookupTXT(context.Background(), "_hint.example.org", ports.HintLookup{})
	require.NoError(t, err)
	assert.Equal(t, []string{"serial=1"}, got)
}

// What a lookup was handed is kept as handed, whatever its caller does next.
func TestHintsKeepsItsOwnCopyOfTheRoutes(t *testing.T) {
	h := fakes.NewHints()
	routes := []ports.ProxyRoute{{URL: "http://127.0.0.1:3128"}}
	_, _ = h.LookupTXT(context.Background(), "_hint.example.org", ports.HintLookup{Proxies: routes})
	routes[0].URL = "changed"
	assert.Equal(t, "http://127.0.0.1:3128", h.Via().Proxies[0].URL)
	got := h.Via()
	got.Proxies[0].URL = "changed too"
	assert.Equal(t, "http://127.0.0.1:3128", h.Via().Proxies[0].URL)
}
