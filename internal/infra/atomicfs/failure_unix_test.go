//go:build unix

package atomicfs_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

func TestWriteFileReportsAnUnwritableDirectory(t *testing.T) {
	dir := t.TempDir()
	unwritable(t, dir)

	err := atomicfs.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600)
	if err == nil {
		t.Fatal("writing into a read-only directory succeeded")
	}
	// Named, not a bare syscall error: an operator reading this has to know
	// which path the manager could not write.
	if !strings.Contains(domain.AsError(err).Message, dir) {
		t.Errorf("the error does not name the directory: %s", domain.AsError(err).Message)
	}
}

// TestMkdirExactSetsTheModeEvenWhenTheDirectoryExists pins the behaviour
// `init --repair` depends on: a directory that exists with the wrong
// permissions is corrected, not left.
func TestMkdirExactSetsTheModeEvenWhenTheDirectoryExists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o777); err != nil {
		t.Fatal(err)
	}

	if err := atomicfs.MkdirExact(dir, 0o700); err != nil {
		t.Fatalf("MkdirExact on an existing directory: %v", err)
	}

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("mode is %04o, want 0700 — a too-permissive directory was left as it was", got)
	}
}

// TestCheckModeReportsRatherThanFails pins the contract doctor depends on: a
// wrong mode is a finding it can print, not an error that aborts the run.
func TestCheckModeReportsRatherThanFails(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o640); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		path       string
		want       fs.FileMode
		ok         bool
		detailHas  string
		wantsError bool
	}{
		{"a matching mode", file, 0o640, true, "", false},
		{"a mode that differs", file, 0o600, false, "0640", false},
		{"a file where a directory belongs", file, fs.ModeDir | 0o755, false, "not a directory", false},
		{"a path that is absent", filepath.Join(dir, "gone"), 0o600, false, "does not exist", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, detail, err := atomicfs.CheckMode(tc.path, tc.want)
			if (err != nil) != tc.wantsError {
				t.Fatalf("error = %v, want error: %v", err, tc.wantsError)
			}
			if ok != tc.ok {
				t.Errorf("ok = %v, want %v (detail %q)", ok, tc.ok, detail)
			}
			if tc.detailHas != "" && !strings.Contains(detail, tc.detailHas) {
				t.Errorf("detail %q does not mention %q", detail, tc.detailHas)
			}
		})
	}
}

// A parent directory WriteFile has to create takes its mode from the file:
// a 0640 state file lands in a 0750 directory, a 0600 backup manifest in a
// 0700 one. The flat 0755 this replaces widened the manager's own tree.
func TestWriteFileDerivesParentDirModeFromTheFile(t *testing.T) {
	root := t.TempDir()

	cases := map[fs.FileMode]fs.FileMode{
		0o640: 0o750,
		0o600: 0o700,
		0o644: 0o755,
	}
	for fileMode, wantDir := range cases {
		dir := filepath.Join(root, fmt.Sprintf("m%04o", fileMode))
		path := filepath.Join(dir, "nested", "file.yaml")
		if err := atomicfs.WriteFile(path, []byte("x\n"), fileMode); err != nil {
			t.Fatal(err)
		}
		for _, created := range []string{dir, filepath.Join(dir, "nested")} {
			info, err := os.Stat(created)
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != wantDir {
				t.Errorf("a %04o file's parent %s has mode %04o, want %04o",
					fileMode, created, perm, wantDir)
			}
		}
	}
}
