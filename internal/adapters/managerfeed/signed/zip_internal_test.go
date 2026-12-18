package signed

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

func writeZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "morzer.zip")
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
	return path
}

// A Windows archive is a zip (RFC 0079 decision 9), and only the binary at
// its top level is the manager: one in a folder is not.
func TestTheWindowsBinaryIsTheZipsTopLevelMorzerExe(t *testing.T) {
	src := writeZip(t, map[string]string{"sub/morzer.exe": "nested", "morzer.exe": "binary", "LICENSE": "text"})
	dst := filepath.Join(t.TempDir(), "unpacked", "morzer.exe")
	require.NoError(t, unzipOne(src, "morzer.exe", dst, maxArchive))
	got, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Equal(t, "binary", string(got))

	none := filepath.Join(t.TempDir(), "morzer.exe")
	require.NoError(t, unzipOne(writeZip(t, map[string]string{"sub/morzer.exe": "nested"}), "morzer.exe", none, maxArchive))
	assert.NoFileExists(t, none, "a binary only in a folder was taken for the manager")

	notZip := filepath.Join(t.TempDir(), "morzer.zip")
	require.NoError(t, os.WriteFile(notZip, []byte("not a zip"), 0o600))
	assert.ErrorContains(t, unzipOne(notZip, "morzer.exe", filepath.Join(t.TempDir(), "x"), maxArchive), "is not a zip archive")
}

// On Windows the release in a directory is the one its zip is listed for;
// the same release's tar.zst for another platform is not this machine's.
func TestAWindowsManagerReadsItsZipFromTheSums(t *testing.T) {
	dir := t.TempDir()
	v := domain.MustParseVersion("1.4.0")
	sums := "aa  " + ports.ManagerArchiveFor(v, "linux", runtime.GOARCH) + "\n" +
		"bb  " + ports.ManagerArchiveFor(domain.MustParseVersion("1.5.0"), "windows", "nonesuch") + "\n" +
		"cc  " + ports.ManagerArchiveFor(v, "windows", runtime.GOARCH) + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, ports.SumsFileName), []byte(sums), 0o600))

	u := ForKey("", nil)
	u.goos = "windows"
	got, err := u.Target(dir)
	require.NoError(t, err)
	assert.Equal(t, "1.4.0", got.String())
	assert.Equal(t, "morzer_1.4.0_windows_"+runtime.GOARCH+".zip", u.archive(v))
}

// The binary in a zip is bounded as it unpacks, whatever size the zip's
// directory claims for it, so a small archive cannot fill the disk.
func TestTheWindowsBinaryIsBoundedAsItUnpacks(t *testing.T) {
	src := writeZip(t, map[string]string{"morzer.exe": "0123456789"})
	assert.ErrorContains(t, unzipOne(src, "morzer.exe", filepath.Join(t.TempDir(), "morzer.exe"), 9),
		"morzer.exe is larger than any release file, 9 bytes")
	require.NoError(t, unzipOne(src, "morzer.exe", filepath.Join(t.TempDir(), "morzer.exe"), 10))
}
