package atomicfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// RFC 0079 decision 29: a file is replaced by handle, with POSIX semantics,
// and only a sharing violation is waited out.

func replacePair(t *testing.T) (from, to string) {
	t.Helper()
	dir := t.TempDir()
	from, to = filepath.Join(dir, "next"), filepath.Join(dir, "rendered")
	require.NoError(t, os.WriteFile(to, []byte("old"), 0o600))
	require.NoError(t, os.WriteFile(from, []byte("new"), 0o600))
	return from, to
}

// hold opens path as another program would, sharing what share says.
func hold(t *testing.T, path string, share uint32) windows.Handle {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	return h
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, want, string(got))
}

// A file held open with delete shared, as a service reading its
// configuration holds it, is replaced at once.
func TestAReplaceGoesOverAFileHeldOpenWithDeleteShared(t *testing.T) {
	from, to := replacePair(t)
	h := hold(t, to, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	defer func() { _ = windows.CloseHandle(h) }()
	require.NoError(t, replaceFile(from, to))
	holds(t, to, "new")
}

// A file held without delete shared, as a scanner holds it, is waited for
// until it is let go.
func TestAReplaceWaitsForAHolderToLetGo(t *testing.T) {
	from, to := replacePair(t)
	h := hold(t, to, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	go func() { time.Sleep(300 * time.Millisecond); _ = windows.CloseHandle(h) }()
	require.NoError(t, replaceFile(from, to))
	holds(t, to, "new")
}

// A holder that never lets go ends the wait with the sharing violation, and
// the file as it was.
func TestAReplaceGivesUpOnAHolderThatNeverLetsGo(t *testing.T) {
	from, to := replacePair(t)
	h := hold(t, to, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	defer func() { _ = windows.CloseHandle(h) }()
	started := time.Now()
	err := replaceFile(from, to)
	require.ErrorIs(t, err, windows.ERROR_SHARING_VIOLATION)
	assert.GreaterOrEqual(t, time.Since(started), (replaceAttempts-1)*replaceWait)
	holds(t, to, "old")
}

// A relative name is replaced too: the new name is made whole first.
func TestAReplaceTakesARelativeName(t *testing.T) {
	from, to := replacePair(t)
	t.Chdir(filepath.Dir(to))
	require.NoError(t, replaceFile(filepath.Base(from), filepath.Base(to)))
	holds(t, to, "new")
}

// The tree copy refuses a link inside it rather than following it out.
func TestACopyRefusesALinkOnWindows(t *testing.T) {
	src, outside := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600))
	if err := os.Symlink(outside, filepath.Join(src, "link")); err != nil {
		t.Skipf("this account cannot make a link: %v", err)
	}
	err := CopyTree(src, filepath.Join(t.TempDir(), "dst"), ExtractLimits{})
	require.Error(t, err)
}

// Free space and writability are read as Windows gives them.
func TestSpaceAndWritabilityOnWindows(t *testing.T) {
	dir := t.TempDir()
	free, err := available(dir)
	require.NoError(t, err)
	assert.Positive(t, free)
	require.NoError(t, Writable(dir))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "the probe was left behind")
}

// longDir is a directory whose path is past MAX_PATH.
func longDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for len(dir) < 300 {
		dir = filepath.Join(dir, strings.Repeat("d", 40))
	}
	require.NoError(t, os.MkdirAll(dir, 0o750))
	return dir
}

// A path past MAX_PATH is opened, renamed over and measured as os does it.
func TestALongPathOnWindows(t *testing.T) {
	dir := longDir(t)
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "current")
	require.NoError(t, os.WriteFile(from, []byte("new"), 0o600))
	require.NoError(t, os.WriteFile(to, []byte("old"), 0o600))
	require.NoError(t, renameByHandle(from, to))
	holds(t, to, "new")
	free, err := available(dir)
	require.NoError(t, err)
	assert.Positive(t, free)
}

// A rendered secret, 0400 and so read-only on Windows, is written over at the
// next render, held open by its reader or not: os.Root's own rename goes over
// neither (RFC 0079 decision 29).
func TestARenderWritesOverAReadOnlyFileItsReaderHolds(t *testing.T) {
	dir := t.TempDir()
	root, err := OpenRoot(dir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	require.NoError(t, WriteFileIn(root, "db_password", []byte("old"), 0o400))
	info, err := os.Stat(filepath.Join(dir, "db_password"))
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o200, "0400 is read-only on Windows")

	require.NoError(t, WriteFileIn(root, "db_password", []byte("new"), 0o400))
	holds(t, filepath.Join(dir, "db_password"), "new")

	h := hold(t, filepath.Join(dir, "db_password"), windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	go func() { time.Sleep(300 * time.Millisecond); _ = windows.CloseHandle(h) }()
	require.NoError(t, WriteFileIn(root, "db_password", []byte("newer"), 0o400))
	holds(t, filepath.Join(dir, "db_password"), "newer")
}

// Chmod gives a file the template its mode names, as task inputs and the
// identity moved aside take theirs (RFC 0079 decision 68).
func TestChmodSetsAFilesTemplate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	ok, _, err := CheckMode(path, 0o444)
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, Chmod(path, 0o444))
	ok, detail, err := CheckMode(path, 0o444)
	require.NoError(t, err)
	assert.True(t, ok, detail)
}

// A uid names no account on Windows: a secret given to one is written, and
// found unchanged at the next render rather than written again, though Go
// shows its 0400 as 0444 (RFC 0079 decision 4).
func TestAnOwnerIsNeitherSetNorComparedOnWindows(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = root.Close() }()

	require.NoError(t, WriteFileInAs(root, "db_password", []byte("x"), 0o400, 65532, 65532))
	assert.True(t, UnchangedIn(root, "db_password", []byte("x"), 0o400, 65532, 65532))
	assert.False(t, UnchangedIn(root, "db_password", []byte("y"), 0o400, 65532, 65532))
	assert.False(t, UnchangedIn(root, "db_password", []byte("x"), 0o600, 65532, 65532))

	// A list widened to Users is written again, read-only bit or not.
	require.NoError(t, applyTemplate(filepath.Join(root.Name(), "db_password"), 0o444, false))
	assert.False(t, UnchangedIn(root, "db_password", []byte("x"), 0o400, 65532, 65532))
	require.NoError(t, WriteFileInAs(root, "db_password", []byte("x"), 0o400, 65532, 65532))
	assert.True(t, UnchangedIn(root, "db_password", []byte("x"), 0o400, 65532, 65532))
}
