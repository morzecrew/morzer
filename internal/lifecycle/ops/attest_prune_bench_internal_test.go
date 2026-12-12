package ops

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// listingStore counts the listings of a target, and fails the delete
// requests it is told to.
type listingStore struct {
	ports.ObjectStore
	listings atomic.Int32
	listed   []string
	refuse   atomic.Int32
}

func (s *listingStore) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	s.listings.Add(1)
	s.listed = append(s.listed, prefix)
	return s.ObjectStore.ObjectKeys(ctx, ref, prefix)
}

func (s *listingStore) DeleteObjects(ctx context.Context, ref ports.TargetRef, keys []string) (int, error) {
	if s.refuse.Add(-1) >= 0 {
		return 0, domain.Internal(nil, "the store timed out")
	}
	return s.ObjectStore.DeleteObjects(ctx, ref, keys)
}

// BenchmarkRemotePruneAmongStatements measures what the prune costs an
// operation with only retention.attestations_remote set, as #721 measured it:
// n statements on this machine, the newest 1,000 of them on one file:// target
// not marked prefix-only, and one more filed and pushed each operation.
func BenchmarkRemotePruneAmongStatements(b *testing.B) {
	for _, n := range []int{1000, 20000, 100000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) { benchmarkRemotePrune(b, n) })
	}
}

func benchmarkRemotePrune(b *testing.B, n int) {
	const bound = 1000
	offsite := b.TempDir()
	registry, err := target.NewRegistry(localdir.New())
	require.NoError(b, err)
	store := &listingStore{ObjectStore: registry}
	d := &Deps{Paths: domain.PathsUnder(b.TempDir(), "demo"), Targets: registry, Objects: store}
	require.NoError(b, os.MkdirAll(d.Paths.AttestationsDir(), 0o755))
	require.NoError(b, os.MkdirAll(d.Paths.ManagerDir(), 0o755))
	inst := domain.Installation{
		Product: "demo", ID: "inst_01M942QNPMS0CDX1NHXW1BFXB3",
		Policy: domain.Policy{RetainAttestationsRemote: bound},
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{{URL: "file://" + offsite}}},
	}
	prefix, err := domain.AttestationPrefix(inst.Product, inst.ID)
	require.NoError(b, err)
	pushed := filepath.Join(offsite, filepath.FromSlash(prefix))
	require.NoError(b, os.MkdirAll(pushed, 0o755))

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	file := func(i int, push bool) {
		at := start.Add(time.Duration(i) * time.Hour)
		id := NewOperationID(at)
		body := sizedStatement(b, id, at, string(domain.StatusSucceeded))
		require.NoError(b, os.WriteFile(filepath.Join(d.Paths.AttestationsDir(), id+".json"), body, 0o644))
		if push {
			require.NoError(b, os.WriteFile(filepath.Join(pushed, id+".json"), body, 0o644))
		}
	}
	for i := range n {
		file(i, i >= n-bound)
	}
	pruneStatements(context.Background(), d, inst)
	store.listings.Store(0)

	// What the order index was rewritten with, when it was.
	index := func() os.FileInfo {
		info, _ := os.Stat(d.Paths.AttestationOrderFile())
		return info
	}
	written := int64(0)
	b.ResetTimer()
	for i := range b.N {
		b.StopTimer()
		file(n+i, true)
		was := index()
		b.StartTimer()
		pruneStatements(context.Background(), d, inst)
		b.StopTimer()
		if now := index(); now != nil && (was == nil || !now.ModTime().Equal(was.ModTime())) {
			written += now.Size()
		}
		b.StartTimer()
	}
	b.StopTimer()
	b.ReportMetric(float64(store.listings.Load())/float64(b.N), "listings/op")
	b.ReportMetric(float64(written)/float64(b.N), "index-B-written/op")
}
