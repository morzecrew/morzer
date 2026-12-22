package atomicfs

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/domain"
)

// daclOf is path's access list, read by the walk's own reader.
func daclOf(t *testing.T, path string) (protectedDACL bool, aces []winACE) {
	t.Helper()
	sd, _, _, err := securityOf(path)
	require.NoError(t, err)
	aces, err = acesOf(sd)
	require.NoError(t, err)
	return protected(sd), aces
}

func grants(aces []winACE, sid string) bool {
	for _, a := range aces {
		if a.allow && a.sid == sid {
			return true
		}
	}
	return false
}

const sidUsers = "S-1-5-32-545"

// A mode names its template (RFC 0079 decision 3): private and shared are
// SYSTEM and Administrators, public adds read for Users, each with
// inheritance off; under a root that is not the machine's the user who made
// the tree keeps full control. CheckMode compares the access list.
func TestAModeSetsTheTemplateItNames(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		mode  fs.FileMode
		users bool
	}{{0o600, false}, {0o640, false}, {0o644, true}, {0o400, false}} {
		t.Run(fmt.Sprintf("%04o", tc.mode), func(t *testing.T) {
			path := filepath.Join(dir, tc.mode.String())
			require.NoError(t, WriteFile(path, []byte("x"), tc.mode))

			isProtected, aces := daclOf(t, path)
			assert.True(t, isProtected, "inheritance off")
			assert.True(t, grants(aces, sidSystem), "SYSTEM")
			assert.True(t, grants(aces, sidAdministrators), "Administrators")
			assert.True(t, grants(aces, currentUser()), "the tree's own user")
			assert.Equal(t, tc.users, grants(aces, sidUsers), "Users")

			ok, detail, err := CheckMode(path, tc.mode)
			require.NoError(t, err)
			assert.True(t, ok, detail)
		})
	}

	t.Run("another mode's template", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "secret")
		require.NoError(t, WriteFile(path, []byte("x"), 0o600))
		ok, detail, err := CheckMode(path, 0o644)
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Equal(t, "access list is not the public template of mode 0644", detail)
	})

	t.Run("the folder a first write makes", func(t *testing.T) {
		sub := filepath.Join(t.TempDir(), "sub")
		require.NoError(t, WriteFile(filepath.Join(sub, "secret"), []byte("x"), 0o600))
		ok, detail, err := CheckMode(sub, 0o700)
		require.NoError(t, err)
		assert.True(t, ok, "private, inheritance off: %s", detail)
	})
}

// A file read by a service's account names it in its access list: written
// with it, unchanged with it, and changed without it, so a render that drops a
// reader writes the file again.
func TestAReaderIsNamedInTheTemplate(t *testing.T) {
	const reader = "S-1-5-80-3292389701-2561378477-2146641465-1454337973-3516939551"
	dir := t.TempDir()
	require.NoError(t, WriteFile(filepath.Join(dir, "secret"), []byte("x"), 0o400, reader))
	_, aces := daclOf(t, filepath.Join(dir, "secret"))
	assert.True(t, grants(aces, reader))
	assert.False(t, grants(aces, sidUsers))

	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	assert.True(t, UnchangedIn(root, "secret", []byte("x"), 0o400, -1, -1, reader))
	assert.False(t, UnchangedIn(root, "secret", []byte("x"), 0o400, -1, -1), "a reader the render no longer names")
	ok, _, err := CheckMode(filepath.Join(dir, "secret"), 0o400)
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, WriteFileInAs(root, "env", []byte("y"), 0o400, -1, -1, reader))
	_, aces = daclOf(t, filepath.Join(dir, "env"))
	assert.True(t, grants(aces, reader))
}

// MatchModes gives a file the template its source's mode names even where the
// mode bits Go shows already match, as they do for any file without the
// read-only attribute.
func TestMatchModesPutsTheTemplateBack(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "app"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dst, "app"), []byte("x"), 0o644))
	info, err := os.Stat(filepath.Join(src, "app"))
	require.NoError(t, err)
	ok, _, err := CheckMode(filepath.Join(dst, "app"), info.Mode().Perm())
	require.NoError(t, err)
	require.False(t, ok, "a file os made inherits its folder's access list")

	require.NoError(t, MatchModes(src, dst))
	ok, detail, err := CheckMode(filepath.Join(dst, "app"), info.Mode().Perm())
	require.NoError(t, err)
	assert.True(t, ok, detail)
}

// A folder made outside atomicfs inherits its parent's access list, which no
// mode names.
func TestCheckModeReportsAnInheritedAccessList(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plain")
	require.NoError(t, os.Mkdir(dir, 0o700))

	ok, detail, err := CheckMode(dir, 0o700)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, "inherits its access list, expected the private template of mode 0700", detail)

	require.NoError(t, MkdirExact(dir, 0o750))
	ok, detail, err = CheckMode(dir, 0o750)
	require.NoError(t, err)
	assert.True(t, ok, detail)
}

// Extraction gives what it writes the template of its mode, its folders
// the public one, as on Linux a release tree is 0755 and its files their own.
func TestExtractionSetsEachEntrysTemplate(t *testing.T) {
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	for _, e := range []struct {
		name string
		mode int64
	}{{"bin/app.exe", 0o755}, {"etc/secret.yaml", 0o600}} {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: e.name, Typeflag: tar.TypeReg, Mode: e.mode, Size: 1}))
		_, err := tw.Write([]byte("x"))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	dst := t.TempDir()
	root, err := os.OpenRoot(dst)
	require.NoError(t, err)
	defer func() { _ = root.Close() }()
	require.NoError(t, (&tarRules{limits: DefaultExtractLimits(), windows: true}).extract(tar.NewReader(&raw), root, "test"))

	for path, mode := range map[string]fs.FileMode{
		"bin": 0o755, "etc": 0o755, `bin\app.exe`: 0o755, `etc\secret.yaml`: normalizeArchiveMode(0o600),
	} {
		ok, detail, err := CheckMode(filepath.Join(dst, path), mode)
		require.NoError(t, err)
		assert.True(t, ok, "%s: %s", path, detail)
	}
}

// The walk passes an entry only SYSTEM, Administrators and TrustedInstaller
// can replace, and names whoever else can (RFC 0079 decision 30): delete, a
// change of access list or owner, a write to a file, the deletion of a
// folder's child. An ACE that only children inherit, and the right to add a
// file or a folder, do not fail it.
func TestTheWalkJudgesOneEntryByItsOwnerAndItsAccessList(t *testing.T) {
	for _, tc := range []struct {
		name string
		sddl string
		dir  bool
		want string
	}{
		{"SYSTEM and Administrators", "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)", false, ""},
		{"TrustedInstaller's own", "O:S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464D:(A;;FA;;;SY)", false, ""},
		{"Users may read", "O:BAD:(A;;FA;;;BA)(A;;0x1200a9;;;BU)", false, ""},
		{"Users may add to a folder", "O:BAD:(A;;FA;;;BA)(A;;0x1200af;;;BU)", true, ""},
		{"an ACE only children inherit", "O:BAD:(A;;FA;;;BA)(A;OICIIO;FA;;;CO)", true, ""},
		{"owned by Users", "O:BUD:(A;;FA;;;BA)", false, "owned by"},
		{"Users may write a file", "O:BAD:(A;;FA;;;BA)(A;;0x2;;;BU)", false, "can be replaced by"},
		{"Users may delete it", "O:BAD:(A;;FA;;;BA)(A;;SD;;;BU)", false, "can be replaced by"},
		{"Users may change its access list", "O:BAD:(A;;FA;;;BA)(A;;WD;;;BU)", false, "can be replaced by"},
		{"Users may delete a folder's child", "O:BAD:(A;;FA;;;BA)(A;;0x40;;;BU)", true, "can be replaced by"},
		{"Everyone has full control", "O:BAD:(A;;FA;;;WD)", false, "can be replaced by"},
		{"a denial is not a grant", "O:BAD:(A;;FA;;;BA)(D;;FA;;;BU)", false, ""},
		{"a conditional grant is a grant", "O:BAD:(A;;FA;;;BA)(XA;;FA;;;BU;(Member_of {SID(BA)}))", false, "can be replaced by"},
		{"an object grant is a grant", "O:BAD:(A;;FA;;;BA)(OA;;WD;bf967aba-0de6-11d0-a285-00aa003049e2;;BU)", false, "can be replaced by"},
		{"an object grant to Administrators", "O:BAD:(A;;FA;;;BA)(OA;;WD;bf967aba-0de6-11d0-a285-00aa003049e2;;BA)", false, ""},
		{"a conditional denial is not a grant", "O:BAD:(A;;FA;;;BA)(XD;;FA;;;BU;(Member_of {SID(BA)}))", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString(tc.sddl)
			require.NoError(t, err)
			who, err := replaceableEntryWindows(`C:\x`, sd, tc.dir)
			require.NoError(t, err)
			if tc.want == "" {
				assert.Empty(t, who)
			} else {
				assert.Contains(t, who, tc.want)
			}
		})
	}
}

// The walk from the volume's root passes what Windows installed, and names
// the user who can replace a file under their own profile.
func TestTheWalkRunsFromTheVolumesRoot(t *testing.T) {
	cmd := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	who, err := ReplaceableByNonRoot(cmd)
	require.NoError(t, err)
	assert.Empty(t, who)

	mine := filepath.Join(t.TempDir(), "morzer.exe")
	require.NoError(t, os.WriteFile(mine, []byte("x"), 0o600))
	who, err = ReplaceableByNonRoot(mine)
	require.NoError(t, err)
	assert.NotEmpty(t, who, "a file in the user's own temp folder is theirs to replace")
}

// requireElevated skips a test that sets Administrators as an owner, which
// only an elevated token may.
func requireElevated(t *testing.T) {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs an elevated token")
	}
}

// The root is made protected, and the layout atomicfs makes in it passes;
// a folder made any other way, one that anyone else can write, and a link
// are each refused, naming the folder (RFC 0079 decisions 2 and 32).
func TestTheProtectedTreeIsMadeAndChecked(t *testing.T) {
	requireElevated(t)
	root := filepath.Join(t.TempDir(), "morzer")
	machineRoot = func() string { return root }
	t.Cleanup(func() { machineRoot = domain.MachineRoot })
	require.NoError(t, EnsureProtectedRoot(root))
	isProtected, aces := daclOf(t, root)
	assert.True(t, isProtected)
	assert.ElementsMatch(t, []string{sidSystem, sidAdministrators}, []string{aces[0].sid, aces[1].sid})
	require.Len(t, aces, 2)

	require.NoError(t, MkdirExact(filepath.Join(root, "etc", "acme"), 0o750))
	require.NoError(t, MkdirListable(filepath.Join(root, "var", "lib")))
	require.NoError(t, MkdirAll(filepath.Join(root, "var", "lib", "acme"), 0o750))
	require.NoError(t, MkdirAll(filepath.Join(root, "opt", "acme", "releases"), 0o755))
	require.NoError(t, CheckProtectedTree(root))
	require.NoError(t, EnsureProtectedRoot(root), "a root that exists is checked, not made again")

	refused := func(why string) {
		t.Helper()
		err := CheckProtectedTree(root)
		require.Error(t, err)
		assert.Contains(t, err.Error(), why)
		assert.Contains(t, err.Error(), "so morzer will not use the tree at "+root)
	}

	run := filepath.Join(root, "run")
	require.NoError(t, os.Mkdir(run, 0o700))
	refused(run + " inherits its permissions")
	require.NoError(t, os.Remove(run))

	require.NoError(t, MkdirAll(run, 0o700))
	require.NoError(t, CheckProtectedTree(root))
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;0x2;;;BU)")
	require.NoError(t, err)
	dacl, _, err := sd.DACL()
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(run, windows.SE_FILE_OBJECT, setProtectedDACL, nil, nil, dacl, nil))
	refused(run + " can be written by")
	require.NoError(t, os.Remove(run))

	require.NoError(t, os.Symlink(t.TempDir(), run))
	refused(run + " is a link or junction")
	require.NoError(t, os.Remove(run))

	// A conditional grant is a grant: no allow type is taken as harmless.
	require.NoError(t, MkdirAll(run, 0o700))
	sd, err = windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(XA;;0x2;;;BU;(Member_of {SID(BA)}))")
	require.NoError(t, err)
	dacl, _, err = sd.DACL()
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(run, windows.SE_FILE_OBJECT, setProtectedDACL, nil, nil, dacl, nil))
	refused(run + " can be written by")
	require.NoError(t, os.Remove(run))

	require.NoError(t, CheckProtectedTree(root))
}

// The root's own folder, made by anyone else, is refused and never repaired.
func TestARootSomeoneElseMadeIsRefused(t *testing.T) {
	requireElevated(t)
	root := filepath.Join(t.TempDir(), "morzer")
	require.NoError(t, os.Mkdir(root, 0o700))
	err := EnsureProtectedRoot(root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), root+" inherits its permissions")
	isProtected, _ := daclOf(t, root)
	assert.False(t, isProtected, "left as it was")
}

// A tree in place goes aside and back while a file in it is held open without
// sharing delete: nothing moves, and the error says why (RFC 0079 decision
// 27). A crash between the renames is undone when the step runs again.
func TestAPlacementMovesNothingWhileAFileInItIsHeld(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, ".staging-1"), filepath.Join(dir, "1.0.0")
	require.NoError(t, os.MkdirAll(a, 0o755))
	require.NoError(t, os.MkdirAll(b, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(a, "from"), []byte("new"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(b, "from"), []byte("old"), 0o600))

	held, err := os.Open(filepath.Join(b, "from"))
	require.NoError(t, err)
	err = SwapDirs(a, b)
	_ = held.Close()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "so nothing has moved")
	got, err := os.ReadFile(filepath.Join(b, "from"))
	require.NoError(t, err)
	assert.Equal(t, "old", string(got))
	assert.NoDirExists(t, asideName(b))

	// Cut short after the first rename: b is missing, and comes back.
	require.NoError(t, os.Rename(b, asideName(b)))
	kept, err := RecoverSwap(b)
	require.NoError(t, err)
	assert.Empty(t, kept)
	got, err = os.ReadFile(filepath.Join(b, "from"))
	require.NoError(t, err)
	assert.Equal(t, "old", string(got))

	// Cut short after the second: the new tree stays, and what it
	// replaced is kept beside it.
	require.NoError(t, os.Rename(b, asideName(b)))
	require.NoError(t, os.Rename(a, b))
	kept, err = RecoverSwap(b)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(filepath.Base(kept), ".staging-debris-"), kept)
	got, err = os.ReadFile(filepath.Join(kept, "from"))
	require.NoError(t, err)
	assert.Equal(t, "old", string(got))
	assert.NoDirExists(t, asideName(b))

	kept, err = RecoverSwap(b)
	require.NoError(t, err)
	assert.Empty(t, kept, "nothing left to undo")
}

// A second rename that fails, here over a file held open in the staged tree,
// puts the tree it set aside back before it returns (RFC 0079 decision 27).
func TestAPlacementPutsTheTreeBackWhenTheSecondRenameFails(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, ".staging-1"), filepath.Join(dir, "1.0.0")
	require.NoError(t, os.MkdirAll(a, 0o755))
	require.NoError(t, os.MkdirAll(b, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(a, "from"), []byte("new"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(b, "from"), []byte("old"), 0o600))

	held, err := os.Open(filepath.Join(a, "from"))
	require.NoError(t, err)
	err = SwapDirs(a, b)
	_ = held.Close()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "which is back as it was")

	got, err := os.ReadFile(filepath.Join(b, "from"))
	require.NoError(t, err)
	assert.Equal(t, "old", string(got))
	got, err = os.ReadFile(filepath.Join(a, "from"))
	require.NoError(t, err)
	assert.Equal(t, "new", string(got))
	assert.NoDirExists(t, asideName(b))
}

// A placement whose last rename fails, putting what b held at a, takes the
// first two back, so its error still means nothing was exchanged.
func TestAPlacementPutsBothTreesBackWhenTheLastRenameFails(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, ".staging-1"), filepath.Join(dir, "1.0.0")
	require.NoError(t, os.MkdirAll(a, 0o755))
	require.NoError(t, os.MkdirAll(b, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(a, "from"), []byte("new"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(b, "from"), []byte("old"), 0o600))
	calls := 0
	swapRename = func(from, to string) error {
		if calls++; calls == 3 {
			return errors.New("the third rename fails")
		}
		return replaceFile(from, to)
	}
	t.Cleanup(func() { swapRename = replaceFile })

	err := SwapDirs(a, b)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is back as it was")
	for path, want := range map[string]string{a: "new", b: "old"} {
		got, err := os.ReadFile(filepath.Join(path, "from"))
		require.NoError(t, err)
		assert.Equal(t, want, string(got), path)
	}
	assert.NoDirExists(t, asideName(b))
}

// install.ps1 makes the machine's root before anything else (RFC 0079
// decision 2), with the access list init makes it with, which is the one
// this package then accepts.
func TestInstallPs1MakesTheRootInitMakes(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "..", "install.ps1"))
	require.NoError(t, err)
	assert.Contains(t, string(body), "$RootSddl = '"+protectedRootSDDL+"'")
}

// A uid owns no file here, so one a secret declares is not compared, as it is
// not set (#898, RFC 0079 decision 4). A file that is not there is still said.
func TestWindowsComparesNoOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o400))
	ok, detail, err := CheckOwner(path, 65532, 65532)
	require.NoError(t, err)
	assert.True(t, ok, detail)

	ok, detail, err = CheckOwner(path+"-missing", 65532, 65532)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, "does not exist", detail)
}
