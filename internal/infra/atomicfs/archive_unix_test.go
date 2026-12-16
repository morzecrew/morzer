//go:build unix

package atomicfs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

func TestArchiveModesAreNormalisedNotTrusted(t *testing.T) {
	src := archive(t,
		entry{name: "wide-open", body: "x", mode: 0o777},
		entry{name: "unreadable", body: "x", mode: 0o000},
	)
	dst := filepath.Join(t.TempDir(), "out")

	if err := atomicfs.ExtractTarZst(src, dst, atomicfs.DefaultExtractLimits()); err != nil {
		t.Fatal(err)
	}

	for name, wantExec := range map[string]bool{"wide-open": true, "unreadable": false} {
		info, err := os.Stat(filepath.Join(dst, name))
		if err != nil {
			t.Fatal(err)
		}
		perm := info.Mode().Perm()
		if perm&0o022 != 0 {
			t.Errorf("%s is mode %04o, which is writable by somebody else", name, perm)
		}
		if got := perm&0o100 != 0; got != wantExec {
			t.Errorf("%s: executable = %v, want %v (mode %04o)", name, got, wantExec, perm)
		}
		if perm&0o400 == 0 {
			t.Errorf("%s is mode %04o, which its own owner cannot read", name, perm)
		}
	}
}
