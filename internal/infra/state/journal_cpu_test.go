//go:build linux || darwin

package state_test

import (
	"context"
	"os"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/ports"
)

// BenchmarkReadingALongJournal reads a journal the size #646 measured on a
// production machine, 8,000 operations of twelve lines each: once as a
// command's first read, and again as its later ones.
func BenchmarkReadingALongJournal(b *testing.B) {
	root := journalOf(b, 8000, 12, false)
	paths := domain.PathsUnder(root, "demo")
	info, err := os.Stat(paths.JournalFile())
	if err != nil {
		b.Fatal(err)
	}
	read := func(b *testing.B, s *state.Store) {
		if _, err := s.Operations(context.Background(), ports.Filter{LastRun: true}); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("first", func(b *testing.B) {
		b.SetBytes(info.Size())
		for range b.N {
			read(b, state.New(paths))
		}
	})
	b.Run("again", func(b *testing.B) {
		s := state.New(paths)
		read(b, s)
		b.ResetTimer()
		for range b.N {
			read(b, s)
		}
	})
}
