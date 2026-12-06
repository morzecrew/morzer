package atomicfs_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// Extraction is where a hostile bundle gets its one chance. Everything below
// is an archive built to trip exactly one refusal, because a single "malformed
// archive" fixture proves only that the first check works.
//
// Refused, never skipped: extracting the good half of a hostile archive
// produces a release that behaves differently from the one that was verified.
//
// **One refusal is not covered here.** `extractFile` bounds the copy as well as
// checking the declared size, because a tar header can claim one byte and the
// stream can carry a gigabyte. `archive/tar` will not write such an archive --
// it refuses with "write too long" -- so building the fixture would mean
// hand-rolling tar records, and the bound is left asserted by reading rather
// than by running. The declared-size check above it, and the total-size bound
// below it, are both covered.

// entry is one tar record, as unreasonable as the test needs it to be.
type entry struct {
	name string
	body string
	typ  byte
	mode int64
	link string
}

// archive builds a tar.zst in memory.
func archive(t *testing.T, entries ...entry) string {
	t.Helper()
	return compress(t, tarOf(t, entries...), "bundle.tar.zst")
}

// tarOf writes the entries as a tar stream.
func tarOf(t *testing.T, entries ...entry) []byte {
	t.Helper()

	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		size := int64(len(e.body))
		hdr := &tar.Header{
			Name: e.name, Typeflag: typ, Mode: mode, Size: size, Linkname: e.link,
		}
		if typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func compress(t *testing.T, data []byte, name string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := zstd.NewWriter(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAWellFormedArchiveExtracts(t *testing.T) {
	src := archive(t,
		entry{name: "manifest.yaml", body: "api_version: v1\n"},
		entry{name: "hooks", typ: tar.TypeDir},
		entry{name: "hooks/migrate", body: "#!/bin/sh\n", mode: 0o755},
	)
	dst := filepath.Join(t.TempDir(), "out")

	if err := atomicfs.ExtractTarZst(src, dst, atomicfs.DefaultExtractLimits()); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dst, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "api_version: v1\n" {
		t.Errorf("contents = %q", data)
	}

	info, err := os.Stat(filepath.Join(dst, "hooks", "migrate"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("the executable bit was lost: %04o", info.Mode().Perm())
	}
	// Normalised, not the archive's: a bundle claiming 0777 must not
	// produce a world-writable file under /opt.
	if info.Mode().Perm()&0o022 != 0 {
		t.Errorf("mode %04o is group- or world-writable", info.Mode().Perm())
	}
}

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

// TestEveryWayAnArchiveCanBeHostileIsRefused. One archive per refusal: a
// single malformed fixture would prove only that the first check works.
func TestEveryWayAnArchiveCanBeHostileIsRefused(t *testing.T) {
	cases := map[string]struct {
		entries []entry
		limits  atomicfs.ExtractLimits
		want    string
	}{
		"a path that escapes the bundle": {
			[]entry{{name: "../../etc/cron.d/backdoor", body: "* * * * * root sh\n"}},
			atomicfs.DefaultExtractLimits(), "escapes the bundle",
		},
		"an absolute path": {
			[]entry{{name: "/etc/shadow", body: "x"}},
			atomicfs.DefaultExtractLimits(), "absolute path",
		},
		"a symlink": {
			[]entry{{name: "sneaky", typ: tar.TypeSymlink, link: "/etc/shadow"}},
			atomicfs.DefaultExtractLimits(), "link",
		},
		"a hard link": {
			[]entry{{name: "sneaky", typ: tar.TypeLink, link: "manifest.yaml"}},
			atomicfs.DefaultExtractLimits(), "link",
		},
		"a device node": {
			[]entry{{name: "dev/null", typ: tar.TypeChar}},
			atomicfs.DefaultExtractLimits(), "non-regular",
		},
		"a fifo": {
			[]entry{{name: "pipe", typ: tar.TypeFifo}},
			atomicfs.DefaultExtractLimits(), "non-regular",
		},
		"too many entries": {
			[]entry{{name: "a", body: "1"}, {name: "b", body: "2"}, {name: "c", body: "3"}},
			atomicfs.ExtractLimits{MaxEntries: 2}, "entry limit",
		},
		"a file where an entry needs a directory": {
			[]entry{{name: "a", body: "1"}, {name: "a/b/c", body: "2"}},
			atomicfs.DefaultExtractLimits(), `cannot create directory "a/b"`,
		},
		"one entry declaring more than the per-file limit": {
			[]entry{{name: "big", body: strings.Repeat("x", 100)}},
			atomicfs.ExtractLimits{MaxFileSize: 10}, "per-file limit",
		},
		"more in total than the limit allows": {
			[]entry{
				{name: "a", body: strings.Repeat("x", 60)},
				{name: "b", body: strings.Repeat("y", 60)},
			},
			atomicfs.ExtractLimits{MaxTotalSize: 100}, "",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			src := archive(t, tc.entries...)
			dst := filepath.Join(t.TempDir(), "out")

			err := atomicfs.ExtractTarZst(src, dst, tc.limits)
			if err == nil {
				t.Fatalf("%s was extracted", name)
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}

			// And nothing escaped while it was being refused.
			if _, statErr := os.Stat("/etc/cron.d/backdoor"); statErr == nil {
				t.Fatal("the extractor wrote outside its destination")
			}
		})
	}
}

func TestArchivesThatAreNotArchives(t *testing.T) {
	dir := t.TempDir()

	notZstd := filepath.Join(dir, "bundle.tar.zst")
	if err := os.WriteFile(notZstd, []byte("this is not compressed"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Valid zstd, but the stream inside it is not a tar.
	notTar := compress(t, []byte("hello, not a tar"), "other.tar.zst")

	// A tar cut in half, which is what an interrupted download leaves.
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	if err := tw.WriteHeader(&tar.Header{
		Name: "manifest.yaml", Size: 1000, Mode: 0o644,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("short")); err != nil {
		t.Fatal(err)
	}
	truncated := compress(t, raw.Bytes(), "truncated.tar.zst")

	for name, src := range map[string]string{
		"not compressed at all": notZstd,
		"compressed, not a tar": notTar,
		"truncated mid-entry":   truncated,
	} {
		t.Run(name, func(t *testing.T) {
			err := atomicfs.ExtractTarZst(src, filepath.Join(t.TempDir(), "out"),
				atomicfs.DefaultExtractLimits())
			if err == nil {
				t.Fatalf("%s was extracted successfully", name)
			}
		})
	}
}

func TestExtractingSomethingThatIsNotThere(t *testing.T) {
	err := atomicfs.ExtractTarZst(filepath.Join(t.TempDir(), "gone.tar.zst"),
		filepath.Join(t.TempDir(), "out"), atomicfs.DefaultExtractLimits())
	if err == nil {
		t.Fatal("an archive that does not exist was extracted")
	}
}

func TestIsTarZst(t *testing.T) {
	for _, yes := range []string{"a.tar.zst", "/opt/x/bundle.tar.zst", "B.TAR.ZST"} {
		if !atomicfs.IsTarZst(yes) {
			t.Errorf("IsTarZst(%q) = false", yes)
		}
	}
	for _, no := range []string{"a.tar.gz", "a.tar", "a.zst", "bundle", "a.tar.zst.sig"} {
		if atomicfs.IsTarZst(no) {
			t.Errorf("IsTarZst(%q) = true", no)
		}
	}
}

// TestTheArchiveRootEntryIsSkippedNotRefused. `tar czf x .` writes a "./"
// entry, and refusing it would refuse every archive made the obvious way.
func TestTheArchiveRootEntryIsSkippedNotRefused(t *testing.T) {
	src := archive(t,
		entry{name: "./", typ: tar.TypeDir},
		entry{name: "./manifest.yaml", body: "api_version: v1\n"},
	)
	dst := filepath.Join(t.TempDir(), "out")

	if err := atomicfs.ExtractTarZst(src, dst, atomicfs.DefaultExtractLimits()); err != nil {
		t.Fatalf("an archive created by `tar czf x .` was refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "manifest.yaml")); err != nil {
		t.Errorf("the entry under ./ did not arrive: %v", err)
	}
}

// TestWriteTarZstRefusesWhatExtractionWouldRefuse.
//
// Two guards, and writing the test found they are not the one guard the code
// reads like. The containment guard fires first and on a different case than
// the format guard, so asserting one message for both would have pinned
// whichever happened to run.
//
// Tested here rather than through `release archive`, where neither is
// reachable: DigestTree refuses a non-regular file first, so a bundle carrying
// one never gets as far as being packed. The guards are backstops, and a test
// in the wrong package would be asserting something else's behaviour.
func TestWriteTarZstRefusesWhatExtractionWouldRefuse(t *testing.T) {
	// The containment guard: os.Root refuses a symlink that leaves the
	// tree at the syscall, before anything asks what kind of file it is.
	t.Run("a symlink out of the bundle", func(t *testing.T) {
		dir := t.TempDir()
		writeArchiveFixture(t, dir, "manifest.yaml")
		if err := os.Symlink("/etc/shadow", filepath.Join(dir, "link")); err != nil {
			t.Skipf("cannot create a symlink here: %v", err)
		}

		out := filepath.Join(t.TempDir(), "out.tar.zst")
		err := atomicfs.WriteTarZst(out, dir, []string{"manifest.yaml", "link"}, time.Unix(0, 0))
		if err == nil {
			t.Fatal("a symlink pointing out of the bundle was packed")
		}
		if !strings.Contains(err.Error(), "escapes") {
			t.Errorf("the refusal should name the containment failure: %v", err)
		}
		assertNoArchiveLeftBehind(t, out)
	})

	// The format guard: anything that opens but is not a regular file.
	// Extraction refuses these, so writing one produces an archive this
	// manager cannot install -- and the vendor finds out from a customer.
	t.Run("something that is not a regular file", func(t *testing.T) {
		dir := t.TempDir()
		writeArchiveFixture(t, dir, "manifest.yaml")
		if err := os.Mkdir(filepath.Join(dir, "compose"), 0o755); err != nil {
			t.Fatal(err)
		}

		out := filepath.Join(t.TempDir(), "out.tar.zst")
		err := atomicfs.WriteTarZst(out, dir, []string{"manifest.yaml", "compose"}, time.Unix(0, 0))
		if err == nil {
			t.Fatal("a directory was packed as a file entry")
		}
		if !strings.Contains(err.Error(), "regular file") {
			t.Errorf("the refusal should say why: %v", err)
		}
		assertNoArchiveLeftBehind(t, out)
	})
}

func writeArchiveFixture(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertNoArchiveLeftBehind: a refused archive must leave neither a truncated
// file that looks finished nor the temporary it was streaming into.
func assertNoArchiveLeftBehind(t *testing.T, out string) {
	t.Helper()

	if _, err := os.Stat(out); err == nil {
		t.Error("a refused archive left a partial file in place")
	}
	entries, err := os.ReadDir(filepath.Dir(out))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".partial") {
			t.Errorf("a refused archive left its temporary file %s behind", e.Name())
		}
	}
}

// ReadFirstArchiveEntry's refusals, which are the whole of what it adds.
//
// Every branch here runs only when the input is malformed, so none of them is
// reached by a passing bundle — which is exactly why they need tests rather
// than the happy path does. A refusal that panics or returns a useless message
// is discovered by the first vendor with a truncated download.
func TestReadFirstArchiveEntryRefusals(t *testing.T) {
	// Not through the branch that names zstd, and that is worth pinning
	// rather than assuming. `zstd.NewReader` is lazy: it accepts the file
	// and the magic-number mismatch surfaces at the first read, so the
	// "not a valid zstd archive" message is unreachable for a file that
	// simply is not one. The refusal a vendor actually meets is the read's,
	// and it still has to be intelligible.
	t.Run("not a zstd archive", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nope.tar.zst")
		if err := os.WriteFile(path, []byte("this is not compressed"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := atomicfs.ReadFirstArchiveEntry(path, "manifest.yaml")
		if err == nil {
			t.Fatal("a file that is not an archive must be refused")
		}
		if !strings.Contains(err.Error(), "cannot read") {
			t.Errorf("the refusal must name the file it could not read: %v", err)
		}
		if !strings.Contains(err.Error(), path) {
			t.Errorf("and which file it was: %v", err)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		_, err := atomicfs.ReadFirstArchiveEntry(
			filepath.Join(t.TempDir(), "absent.tar.zst"), "manifest.yaml")
		if err == nil {
			t.Fatal("a path that is not there must be refused")
		}
	})

	t.Run("no entries at all", func(t *testing.T) {
		empty := t.TempDir()
		src := filepath.Join(empty, "src")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(empty, "empty.tar.zst")
		if err := atomicfs.WriteTarZst(path, src, nil, time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
		_, err := atomicfs.ReadFirstArchiveEntry(path, "manifest.yaml")
		if err == nil {
			t.Fatal("an archive with no entries must be refused")
		}
		if !strings.Contains(err.Error(), "no entries") {
			t.Errorf("the refusal must name the emptiness: %v", err)
		}
	})

	t.Run("an entry larger than the bound", func(t *testing.T) {
		dir := t.TempDir()
		// The bound exists because this read happens before anything has
		// established what the archive is, so an archive could otherwise
		// declare its own budget in a file large enough to be the attack.
		big := make([]byte, (1<<20)+1)
		if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), big, 0o644); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "big.tar.zst")
		if err := atomicfs.WriteTarZst(path, dir, []string{"manifest.yaml"}, time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
		_, err := atomicfs.ReadFirstArchiveEntry(path, "manifest.yaml")
		if err == nil {
			t.Fatal("an oversized first entry must be refused rather than read")
		}
		if !strings.Contains(err.Error(), "larger than") {
			t.Errorf("the refusal must say it was too large: %v", err)
		}
	})

	t.Run("the happy path still works", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte("api_version: v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "ok.tar.zst")
		if err := atomicfs.WriteTarZst(path, dir, []string{"manifest.yaml"}, time.Unix(0, 0)); err != nil {
			t.Fatal(err)
		}
		data, err := atomicfs.ReadFirstArchiveEntry(path, "manifest.yaml")
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "api_version: v1\n" {
			t.Errorf("content = %q", data)
		}
	})
}

// layer writes the entries as a gzip tar layer, the form a native payload's
// layers take (RFC 0074 §5.3).
func layer(t *testing.T, entries ...entry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "layer.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := gzip.NewWriter(f)
	if _, err := zw.Write(tarOf(t, entries...)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// A payload's layers are applied in order into one tree, and may share a
// directory. Modes are the release extractor's: the executable bit alone.
func TestPayloadLayersExtractInOrderIntoOneTree(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "tree")
	err := atomicfs.ExtractTarGzLayers([]string{
		layer(t,
			entry{name: "usr/", typ: tar.TypeDir},
			entry{name: "usr/local/bin/xray", body: "bin", mode: 0o777}),
		layer(t,
			entry{name: "usr/local/", typ: tar.TypeDir},
			entry{name: "usr/local/share/xray/geoip.dat", body: "geo", mode: 0o600}),
	}, dst, atomicfs.DefaultExtractLimits())
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{
		"usr/local/bin/xray":             0o755,
		"usr/local/share/xray/geoip.dat": 0o644,
	} {
		info, err := os.Stat(filepath.Join(dst, rel))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s is %04o, want %04o", rel, info.Mode().Perm(), want)
		}
	}
}

// What a payload refuses beyond what a bundle does: it only adds files, so a
// whiteout has nothing to remove and a file two entries write has no answer
// (§5.3). And one budget spans every layer: a limit a payload could reset by
// splitting itself in two would bound nothing.
func TestPayloadLayersRefuseWhatOnlyAddingFilesRulesOut(t *testing.T) {
	cases := map[string]struct {
		layers [][]entry
		limits atomicfs.ExtractLimits
		want   string
	}{
		"a whiteout": {
			[][]entry{{{name: "usr/.wh.xray", body: ""}}},
			atomicfs.DefaultExtractLimits(), "whiteout",
		},
		"an opaque whiteout": {
			[][]entry{{{name: "usr/.wh..wh..opq", body: ""}}},
			atomicfs.DefaultExtractLimits(), "whiteout",
		},
		"a whiteout directory": {
			[][]entry{{{name: ".wh.usr", typ: tar.TypeDir}}},
			atomicfs.DefaultExtractLimits(), "whiteout",
		},
		"a file two layers write": {
			[][]entry{{{name: "bin/xray", body: "one"}}, {{name: "bin/xray", body: "two"}}},
			atomicfs.DefaultExtractLimits(), "written twice",
		},
		"a file one layer writes twice": {
			[][]entry{{{name: "bin/xray", body: "one"}, {name: "bin/xray", body: "two"}}},
			atomicfs.DefaultExtractLimits(), "written twice",
		},
		"a directory where a layer wrote a file": {
			[][]entry{{{name: "bin", body: "one"}}, {{name: "bin", typ: tar.TypeDir}}},
			atomicfs.DefaultExtractLimits(), "not a directory",
		},
		"a file where a layer made a directory": {
			[][]entry{{{name: "bin", typ: tar.TypeDir}}, {{name: "bin", body: "one"}}},
			atomicfs.DefaultExtractLimits(), "written twice",
		},
		"a link inside the payload": {
			[][]entry{{{name: "bin/xray", body: "x"}, {name: "bin/run", typ: tar.TypeSymlink, link: "xray"}}},
			atomicfs.DefaultExtractLimits(), "link",
		},
		"more entries across layers than the limit": {
			[][]entry{{{name: "a", body: "1"}, {name: "b", body: "2"}}, {{name: "c", body: "3"}}},
			atomicfs.ExtractLimits{MaxEntries: 2}, "entry limit",
		},
		"more bytes across layers than the limit": {
			[][]entry{{{name: "a", body: strings.Repeat("x", 60)}}, {{name: "b", body: strings.Repeat("y", 60)}}},
			atomicfs.ExtractLimits{MaxTotalSize: 100}, "size limits",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var layers []string
			for _, entries := range tc.layers {
				layers = append(layers, layer(t, entries...))
			}
			err := atomicfs.ExtractTarGzLayers(layers, filepath.Join(t.TempDir(), "tree"), tc.limits)
			if err == nil {
				t.Fatalf("%s was extracted", name)
			}
			if !errors.Is(err, domain.ErrValidation) {
				t.Errorf("not a validation error: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
		})
	}
}

func TestAPayloadLayerThatIsNotGzipIsRefused(t *testing.T) {
	notGzip := archive(t, entry{name: "bin/xray", body: "x"}) // zstd
	err := atomicfs.ExtractTarGzLayers([]string{notGzip}, filepath.Join(t.TempDir(), "tree"),
		atomicfs.DefaultExtractLimits())
	if err == nil || !strings.Contains(err.Error(), "is not a gzip layer") {
		t.Fatalf("a zstd stream was read as a gzip layer: %v", err)
	}
}

// The payload rules are the payload's. A release bundle whose archive names a
// file twice extracts as it always has, the later entry winning, so no bundle
// that installs today is refused by them.
func TestABundleStillLetsALaterEntryReplaceAnEarlierOne(t *testing.T) {
	src := archive(t,
		entry{name: "notes.txt", body: "first"},
		entry{name: "notes.txt", body: "second"},
		entry{name: ".wh.kept", body: "a bundle may name a file this way"},
	)
	dst := filepath.Join(t.TempDir(), "out")
	if err := atomicfs.ExtractTarZst(src, dst, atomicfs.DefaultExtractLimits()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "second" {
		t.Errorf("notes.txt = %q", data)
	}
	if _, err := os.Stat(filepath.Join(dst, ".wh.kept")); err != nil {
		t.Errorf("a bundle's .wh. file was not extracted: %v", err)
	}
}

// extractors runs one archive's entries through both extractors, which share
// their rules: a release bundle's, and a native payload's single layer.
var extractors = map[string]func(t *testing.T, dst string, limits atomicfs.ExtractLimits, entries ...entry) error{
	"a release bundle": func(t *testing.T, dst string, limits atomicfs.ExtractLimits, entries ...entry) error {
		return atomicfs.ExtractTarZst(archive(t, entries...), dst, limits)
	},
	"a native payload": func(t *testing.T, dst string, limits atomicfs.ExtractLimits, entries ...entry) error {
		return atomicfs.ExtractTarGzLayers([]string{layer(t, entries...)}, dst, limits)
	},
}

// assertNothingUnder fails when a refusal left anything under dst.
func assertNothingUnder(t *testing.T, dst string) {
	t.Helper()
	left, err := os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		t.Errorf("the refusal left %s under the destination", e.Name())
	}
}

// The parents an entry implies are directories the extractor makes, so they
// count against MaxEntries as a listed directory does (#577). One header ten
// levels deep is eleven entries, and a limit of ten refuses it before making
// any of them.
func TestTheDirectoriesAnEntryImpliesCountAgainstTheEntryLimit(t *testing.T) {
	deep := entry{name: strings.Repeat("d/", 10) + "f", body: "x"}
	for name, extract := range extractors {
		t.Run(name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "out")
			err := extract(t, dst, atomicfs.ExtractLimits{MaxEntries: 10}, deep)
			if err == nil {
				t.Fatal("ten directories and a file were made under a limit of ten entries")
			}
			if !strings.Contains(err.Error(), "needs 10 more directories") {
				t.Errorf("not refused for the directories the entry needs: %v", err)
			}
			assertNothingUnder(t, dst)

			if err := extract(t, filepath.Join(t.TempDir(), "out"),
				atomicfs.ExtractLimits{MaxEntries: 11}, deep); err != nil {
				t.Errorf("eleven entries were refused under a limit of eleven: %v", err)
			}

			// A listed directory past the limit is refused the same way.
			err = extract(t, filepath.Join(t.TempDir(), "out"), atomicfs.ExtractLimits{MaxEntries: 10},
				entry{name: strings.Repeat("d/", 11), typ: tar.TypeDir})
			if err == nil || !strings.Contains(err.Error(), "needs 11 more directories") {
				t.Errorf("a directory eleven deep was not refused under a limit of ten: %v", err)
			}

			// And they stay counted for the entries after it.
			err = extract(t, filepath.Join(t.TempDir(), "out"), atomicfs.ExtractLimits{MaxEntries: 3},
				entry{name: "d/d/f", body: "x"}, entry{name: "g", body: "y"})
			if err == nil || !strings.Contains(err.Error(), "entry limit of 3 files and directories") {
				t.Errorf("an earlier entry's directories did not count against a later entry: %v", err)
			}
		})
	}
}

// A path deeper than any bundle or image has is refused, since the work of
// making its directories grows with the square of its depth however few of
// them there are.
func TestAPathDeeperThanTheDepthLimitIsRefused(t *testing.T) {
	for name, extract := range extractors {
		t.Run(name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "out")
			err := extract(t, dst, atomicfs.DefaultExtractLimits(),
				entry{name: strings.Repeat("d/", 64) + "f", body: "x"})
			if err == nil {
				t.Fatal("a path 65 deep was extracted")
			}
			if !strings.Contains(err.Error(), "65 deep, past the limit of 64") {
				t.Errorf("not refused for its depth: %v", err)
			}
			assertNothingUnder(t, dst)

			if err := extract(t, filepath.Join(t.TempDir(), "out"), atomicfs.DefaultExtractLimits(),
				entry{name: strings.Repeat("d/", 63) + "f", body: "x"}); err != nil {
				t.Errorf("a path 64 deep was refused: %v", err)
			}
		})
	}
}

// A directory counts once however many entries it holds, and a listed one
// counts as its own entry rather than twice. An image's layers list every
// directory and `release archive` lists none, so charging a directory again
// for each entry under it would refuse both.
func TestADirectoryCountsOnceHoweverManyEntriesItHolds(t *testing.T) {
	entries := []entry{
		{name: "a/b/f", body: "1"},        // f, a and a/b
		{name: "a/b/g", body: "2"},        // g
		{name: "a/b/c", typ: tar.TypeDir}, // c
		{name: "a/b/c/h", body: "3"},      // h
	}
	for name, extract := range extractors {
		t.Run(name, func(t *testing.T) {
			if err := extract(t, filepath.Join(t.TempDir(), "out"),
				atomicfs.ExtractLimits{MaxEntries: 6}, entries...); err != nil {
				t.Errorf("six entries were refused under a limit of six: %v", err)
			}
		})
	}

	// A directory listed after a file implied it was made once, so it
	// counts once: two headers, and two things made.
	for name, extract := range extractors {
		t.Run(name+", listed after it was implied", func(t *testing.T) {
			if err := extract(t, filepath.Join(t.TempDir(), "out"), atomicfs.ExtractLimits{MaxEntries: 2},
				entry{name: "a/f", body: "1"}, entry{name: "a", typ: tar.TypeDir}); err != nil {
				t.Errorf("a directory listed after it was implied counted twice: %v", err)
			}
		})
	}

	// What an earlier layer made is there for a later one, as the budget is.
	t.Run("across a payload's layers", func(t *testing.T) {
		err := atomicfs.ExtractTarGzLayers([]string{
			layer(t, entry{name: "usr/bin/a", body: "1"}), // a, usr and usr/bin
			layer(t, entry{name: "usr/bin/b", body: "2"}), // b
		}, filepath.Join(t.TempDir(), "tree"), atomicfs.ExtractLimits{MaxEntries: 4})
		if err != nil {
			t.Errorf("four entries across two layers were refused under a limit of four: %v", err)
		}
	})
}

// A refusal quotes at most 120 characters of the name: the depth limit bounds
// how many components a path has, not how long one is.
func TestARefusalForTheDirectoriesBoundsTheNameItQuotes(t *testing.T) {
	long := strings.TrimSuffix(strings.Repeat(strings.Repeat("x", 250)+"/", 15), "/")
	for name, extract := range extractors {
		t.Run(name, func(t *testing.T) {
			err := extract(t, filepath.Join(t.TempDir(), "out"), atomicfs.ExtractLimits{MaxEntries: 10},
				entry{name: long + "/" + strings.Repeat("d/", 10) + "f", body: "x"})
			if err == nil || !strings.Contains(err.Error(), "more directories") {
				t.Fatalf("not refused for its directories: %.200v", err)
			}
			if strings.Contains(err.Error(), strings.Repeat("x", 121)) {
				t.Errorf("the refusal quotes %d bytes of the name", len(err.Error()))
			}
		})
	}
}

// A directory entry over a path an earlier entry wrote as a file is refused by
// both extractors (#599). A bundle used to pass it and keep the file, so the
// entry it declared never existed and a later file under it failed without the
// cause.
func TestADirectoryOverAFileIsRefused(t *testing.T) {
	for name, extract := range extractors {
		t.Run(name, func(t *testing.T) {
			err := extract(t, filepath.Join(t.TempDir(), "out"), atomicfs.DefaultExtractLimits(),
				entry{name: "a", body: "x"}, entry{name: "a/", typ: tar.TypeDir})
			if err == nil || !strings.Contains(err.Error(), `makes "a" a directory where an earlier entry wrote a file`) {
				t.Errorf("a directory over a file was not refused by name: %v", err)
			}
		})
	}
}

// Every refusal clips the entry's name, as the depth refusal does: a tar name
// has no limit short of the reader's PAX cap, and the refusal is printed to an
// operator (#599).
func TestARefusalClipsTheEntryName(t *testing.T) {
	// Fifteen names of 250 bytes: each one a filesystem takes, 3,765 in all.
	long := strings.TrimSuffix(strings.Repeat(strings.Repeat("n", 250)+"/", 15), "/")
	cases := map[string][]entry{
		"a name no filesystem takes": {{name: strings.Repeat("n", 4000), body: "x"}},
		"a link":                     {{name: long, typ: tar.TypeSymlink, link: "x"}},
		"a non-regular entry":        {{name: long, typ: tar.TypeFifo}},
		"an absolute path":           {{name: "/" + long, body: "x"}},
		"an escaping path":           {{name: "../" + long, body: "x"}},
		"an oversized file":          {{name: long, body: "xx"}},
		"a directory over a file": {
			{name: long, body: "x"}, {name: long + "/", typ: tar.TypeDir},
		},
	}
	for name, entries := range cases {
		for kind, extract := range extractors {
			t.Run(name+" in "+kind, func(t *testing.T) {
				limits := atomicfs.DefaultExtractLimits()
				limits.MaxFileSize = 1
				err := extract(t, filepath.Join(t.TempDir(), "out"), limits, entries...)
				if err == nil {
					t.Fatal("not refused")
				}
				if len(err.Error()) > 600 {
					t.Errorf("the refusal quotes the whole name, %d bytes: %.200s", len(err.Error()), err)
				}
			})
		}
	}
}

// A writer refuses what every install would: more files and the directories
// they imply than the entry limit, or a path deeper than the extractor takes
// (#599).
func TestCheckEntriesRefusesWhatAnInstallWould(t *testing.T) {
	limits := atomicfs.ExtractLimits{MaxEntries: 5}
	// Three files and the two directories they imply: five.
	fits := []string{"a/b/f", "a/g", "h"}
	if err := atomicfs.CheckEntries(fits, limits); err != nil {
		t.Errorf("five entries were refused under a limit of five: %v", err)
	}
	if err := atomicfs.ExtractTarZst(archive(t, entry{name: "a/b/f", body: "x"}, entry{name: "a/g", body: "x"},
		entry{name: "h", body: "x"}), filepath.Join(t.TempDir(), "out"), limits); err != nil {
		t.Errorf("the extractor refused what the check let through: %v", err)
	}
	over := append(fits, "a/b/c/i")
	err := atomicfs.CheckEntries(over, limits)
	if err == nil || !strings.Contains(err.Error(), "7 files and directories, past the limit of 5") {
		t.Errorf("seven entries were not refused under a limit of five: %v", err)
	}
	if err := atomicfs.ExtractTarZst(archive(t, entry{name: "a/b/f", body: "x"}, entry{name: "a/g", body: "x"},
		entry{name: "h", body: "x"}, entry{name: "a/b/c/i", body: "x"}),
		filepath.Join(t.TempDir(), "out"), limits); err == nil {
		t.Error("the extractor took what the check refused")
	}

	deep := strings.Repeat("d/", 64) + "f"
	err = atomicfs.CheckEntries([]string{deep}, atomicfs.DefaultExtractLimits())
	if err == nil || !strings.Contains(err.Error(), "65 deep, past the limit of 64") {
		t.Errorf("a path 65 deep was not refused: %v", err)
	}
	if err := atomicfs.CheckEntries([]string{strings.Repeat("d/", 63) + "f"}, atomicfs.DefaultExtractLimits()); err != nil {
		t.Errorf("a path 64 deep was refused: %v", err)
	}

	// 128 characters, which APFS takes as a name, in 256 bytes, which the
	// extractor refuses.
	long := "a/" + strings.Repeat("é", 128)
	err = atomicfs.CheckEntries([]string{long}, atomicfs.DefaultExtractLimits())
	if err == nil || !strings.Contains(err.Error(), "256 bytes long, past the 255") {
		t.Errorf("a name of 256 bytes was not refused: %v", err)
	}
	if err := atomicfs.ExtractTarZst(archive(t, entry{name: long, body: "x"}),
		filepath.Join(t.TempDir(), "out"), atomicfs.DefaultExtractLimits()); err == nil {
		t.Error("the extractor took what the check refused")
	}
	if err := atomicfs.CheckEntries([]string{"a/" + strings.Repeat("n", 255)}, atomicfs.DefaultExtractLimits()); err != nil {
		t.Errorf("a name of 255 bytes was refused: %v", err)
	}
}
