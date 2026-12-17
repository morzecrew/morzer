//go:build unix

package atomicfs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

func TestCopyTreeCopiesAndPreservesTheExecutableBit(t *testing.T) {
	src := tree(t, map[string]string{
		"manifest.yaml":        "api_version: v1\n",
		"hooks/migrate":        "#!/bin/sh\n",
		"compose/compose.yaml": "services: {}\n",
	})
	if err := os.Chmod(filepath.Join(src, "hooks", "migrate"), 0o755); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "release")
	if err := atomicfs.CopyTree(src, dst, atomicfs.DefaultExtractLimits()); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"manifest.yaml", "hooks/migrate", "compose/compose.yaml"} {
		if _, err := os.Stat(filepath.Join(dst, name)); err != nil {
			t.Errorf("%s did not arrive: %v", name, err)
		}
	}

	// Whether a hook can run is part of what the bundle is, and the digest
	// covers it -- so a copy that lost the bit would produce a release that
	// no longer matches its own digest.
	info, err := os.Stat(filepath.Join(dst, "hooks", "migrate"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("the executable bit was lost: mode %04o", info.Mode().Perm())
	}
}

// TestCopyTreeIntoSomewhereItCannotWrite is the full-disk and read-only-mount
// case, provoked with a permission that produces the same syscall error.
func TestCopyTreeIntoSomewhereItCannotWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}

	src := tree(t, map[string]string{"manifest.yaml": "x"})
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	err := atomicfs.CopyTree(src, filepath.Join(parent, "out"),
		atomicfs.DefaultExtractLimits())
	if err == nil {
		t.Fatal("a copy into an unwritable directory reported success")
	}
}

func TestDigestTreeCoversPathsModesAndContents(t *testing.T) {
	base := map[string]string{"a.txt": "hello", "b.txt": "world"}
	original, err := atomicfs.DigestTree(tree(t, base))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("changed content", func(t *testing.T) {
		got, err := atomicfs.DigestTree(tree(t, map[string]string{
			"a.txt": "hello!", "b.txt": "world",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got == original {
			t.Error("changing a byte did not change the digest")
		}
	})

	t.Run("moved file", func(t *testing.T) {
		// Moving a file changes the release even when no byte of content
		// does, so the path is part of the hash.
		got, err := atomicfs.DigestTree(tree(t, map[string]string{
			"sub/a.txt": "hello", "b.txt": "world",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got == original {
			t.Error("moving a file did not change the digest")
		}
	})

	t.Run("the executable bit", func(t *testing.T) {
		dir := tree(t, base)
		if err := os.Chmod(filepath.Join(dir, "a.txt"), 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := atomicfs.DigestTree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got == original {
			t.Error("making a file executable did not change the digest, so a " +
				"bundle whose hook gained the ability to run would verify " +
				"against the old digest")
		}
	})

	t.Run("the group and world bits do not count", func(t *testing.T) {
		// They vary with the umask of whoever unpacked the bundle, and
		// folding them in would make the digest depend on the unpacking
		// environment rather than on the bundle.
		dir := tree(t, base)
		if err := os.Chmod(filepath.Join(dir, "a.txt"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := atomicfs.DigestTree(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got != original {
			t.Errorf("the group bits changed the digest: %s vs %s", got, original)
		}
	})

	t.Run("an ambiguous split", func(t *testing.T) {
		// Without a separator, a file "a" holding "bc" and a file "ab"
		// holding "c" would hash identically.
		one, err := atomicfs.DigestTree(tree(t, map[string]string{"a": "bc"}))
		if err != nil {
			t.Fatal(err)
		}
		two, err := atomicfs.DigestTree(tree(t, map[string]string{"ab": "c"}))
		if err != nil {
			t.Fatal(err)
		}
		if one == two {
			t.Error("two different trees hash identically")
		}
	})
}
