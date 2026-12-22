// Package atomicfs provides crash-safe file writes and traversal-proof
// filesystem access.
//
// Two guarantees matter here. First, a write either happens completely or not
// at all: a half-written installation.yaml would make every subsequent command
// fail on a parse error rather than on the original problem. Second, paths
// derived from release-supplied input cannot escape the directory they are
// meant to stay in -- enforced through os.Root, so containment is the kernel's
// job rather than a string-comparison the next refactor might weaken.
package atomicfs

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// WriteFile writes data to path atomically: a temporary file in the same
// directory, fsync, rename, then fsync of the directory.
//
// The temp file is created in the destination directory rather than /tmp
// because rename is only atomic within a filesystem, and /tmp is frequently a
// different one.
//
// On Windows each of readers, a SID, may read the file besides those its mode
// names (RFC 0079 decision 4); elsewhere they are not read.
func WriteFile(path string, data []byte, mode fs.FileMode, readers ...string) error {
	// Captured before MkdirAll: every directory it is about to create needs
	// its own entry made durable afterwards, up to and including the first
	// ancestor that already existed -- whose entry for the new chain is the
	// one that must land.
	created := missingAncestors(filepath.Dir(path))
	if err := MkdirAll(filepath.Dir(path), parentDirMode(mode)); err != nil {
		return err
	}

	dir := filepath.Dir(path)
	t, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return domain.Internal(err, "cannot create temporary file next to %s", path)
	}
	// Cleanup runs on every path that did not reach the rename. After a
	// successful one the temporary name is gone and both calls are no-ops.
	defer func() {
		_ = t.Close()
		_ = os.Remove(t.Name())
	}()

	// Chmod before the rename: a file that exists briefly with default
	// permissions is a file that could be read in that window, and secret
	// state passes through here. os.CreateTemp opens at 0600, so the window
	// is narrower than the final mode rather than wider -- but only until
	// this widens it, which must happen before the file has its real name.
	if err := chmodFile(t, t.Name(), mode, readers...); err != nil {
		return domain.Internal(err, "cannot set mode %04o on temporary file for %s", mode.Perm(), path)
	}
	if _, err := t.Write(data); err != nil {
		return domain.Internal(err, "cannot write %s", path)
	}
	// Sync before the rename, not after: a rename that lands ahead of the
	// contents leaves the old name pointing at a file of zeros.
	if err := t.Sync(); err != nil {
		return domain.Internal(err, "cannot flush %s", path)
	}
	if err := t.Close(); err != nil {
		return domain.Internal(err, "cannot close temporary file for %s", path)
	}
	if err := replaceFile(t.Name(), path); err != nil {
		return domain.Internal(err, "cannot atomically replace %s", path)
	}
	// The rename fsyncs nothing, so without this its directory entry can be
	// lost to a power cut after this function reported success -- state and
	// reality then disagree about which file exists. Deepest first, then
	// each newly created ancestor: a synced child entry inside an unsynced
	// parent is still lost.
	SyncDir(dir)
	for _, d := range created {
		SyncDir(d)
	}
	return nil
}

// missingAncestors lists dir and every ancestor that does not exist yet,
// deepest first, ending with the first one that does -- the set whose entries
// a following MkdirAll creates and a durability-conscious caller must sync.
func missingAncestors(dir string) []string {
	var out []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			if len(out) > 0 {
				// Only interesting when something below it was
				// created: its entry for the new chain.
				out = append(out, d)
			}
			return out
		}
		out = append(out, d)
		if d == filepath.Dir(d) {
			return out
		}
	}
}

// CreateExclusive writes data to path at mode unless something is already
// there, and reports whether it was the one that wrote it. path's directory
// must exist.
//
// Written whole and synced under a temporary name, then hard-linked into
// place. A link to a complete file is created or refused in one step, so path
// is never seen half-written, and of callers racing to create it exactly one
// wins: a rename would let the last writer replace the first, and O_EXCL on the
// final name makes the file visible before its bytes are.
func CreateExclusive(path string, data []byte, mode fs.FileMode) (bool, error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return false, err
	}
	// The link is what keeps the file; the temporary name always goes.
	defer func() { _ = os.Remove(tmp.Name()) }()

	writeErr := chmodFile(tmp, tmp.Name(), mode)
	if writeErr == nil {
		_, writeErr = tmp.Write(data)
	}
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if err := tmp.Close(); writeErr == nil {
		writeErr = err
	}
	if writeErr != nil {
		return false, writeErr
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, err
	}
	SyncDir(dir)
	return true, nil
}

// SyncDir fsyncs a directory, making a rename or create inside it durable.
//
// Failure is deliberately swallowed, matching syncDirIn: the data itself is
// already written, only the ordering guarantee weakens, and failing an
// operation because a directory could not be fsynced would be worse.
func SyncDir(path string) {
	d, err := os.Open(path)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }()
	_ = d.Sync()
}

// SyncFile fsyncs an already-written file by path, and the directory holding
// it: file bytes without a durable directory entry are still a file that never
// existed.
//
// For artifacts written by something else -- a helper container streaming a
// volume tarball, a subprocess -- where the writer's descriptor is out of
// reach. An artifact whose entire purpose is surviving a crash is worth the
// explicit flush.
func SyncFile(path string) error {
	f, err := openToSync(path)
	if err != nil {
		return domain.Internal(err, "cannot open %s to flush it", path)
	}
	defer func() { _ = f.Close() }()
	if err := f.Sync(); err != nil {
		return domain.Internal(err, "cannot flush %s to disk", path)
	}
	SyncDir(filepath.Dir(path))
	return nil
}

// SyncTree fsyncs every directory under root, root included, so each file and
// subdirectory entry created inside the tree is durable. File *contents* are
// the writers' business (extractFile and copyFileIn fsync their own); this is
// the directory half they cannot reach. Same swallowed-failure stance as
// SyncDir.
func SyncTree(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			SyncDir(p)
		}
		return nil
	})
}

// WriteFileIn writes atomically inside a root, refusing paths that escape it.
// rel is interpreted relative to the root.
//
// os.Root resolves every component while refusing to traverse a symlink out of
// the tree, so a bundle whose manifest points a config target at
// ../../etc/shadow fails at the syscall rather than at a check someone
// remembered to write.
func WriteFileIn(root *os.Root, rel string, data []byte, mode fs.FileMode) error {
	return WriteFileInAs(root, rel, data, mode, -1, -1)
}

// WriteFileInAs is WriteFileIn giving the file to uid and gid, as os.Chown
// takes them: -1 leaves either one with the writer. Readers are WriteFile's.
//
// The owner is set on the temp file, after the mode and before the rename, so
// the file never exists at its final name with the wrong owner. On Windows a
// uid names no account, and none is set (RFC 0079 decision 4).
func WriteFileInAs(root *os.Root, rel string, data []byte, mode fs.FileMode, uid, gid int, readers ...string) error {
	if !uidsNameAccounts {
		uid, gid = -1, -1
	}
	rel, err := cleanRel(rel)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(rel); dir != "." {
		if err := mkdirAllIn(root, dir, 0o755); err != nil {
			return err
		}
	}

	// os.Root has no atomic-replace helper, so the temp-then-rename dance
	// is done by hand against the root's own Create and Rename.
	tmp := rel + ".tmp-" + randomSuffix()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return domain.Internal(err, "cannot create %s inside %s", tmp, root.Name())
	}
	cleanup := func() { _ = f.Close(); _ = root.Remove(tmp) }

	if _, err := f.Write(data); err != nil {
		cleanup()
		return domain.Internal(err, "cannot write %s", rel)
	}
	// Create honours mode only modulo umask, so set it explicitly.
	if err := chmodFile(f, filepath.Join(root.Name(), tmp), mode, readers...); err != nil {
		cleanup()
		return domain.Internal(err, "cannot set mode on %s", rel)
	}
	if uid != -1 || gid != -1 {
		if err := f.Chown(uid, gid); err != nil {
			cleanup()
			return domain.Internal(err, "cannot give %s to %d:%d", rel, uid, gid)
		}
	}
	// After the mode and the owner, so the fsync makes them durable with the
	// data before the rename publishes the file.
	if err := f.Sync(); err != nil {
		cleanup()
		return domain.Internal(err, "cannot fsync %s", rel)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmp)
		return domain.Internal(err, "cannot close %s", rel)
	}
	if err := renameIn(root, tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return domain.Internal(err, "cannot rename %s into place", rel)
	}
	return syncDirIn(root, filepath.Dir(rel))
}

// UnchangedIn reports whether rel inside root is already the regular file
// WriteFileInAs would leave: data, at mode, owned by uid and gid, where -1 is
// the writer's own id, and on Windows readable by readers. A file whose group
// came from its directory instead, as on a Mac, reads as changed, which costs
// only the write.
func UnchangedIn(root *os.Root, rel string, data []byte, mode fs.FileMode, uid, gid int, readers ...string) bool {
	// The size first, so a file of any size is read only when it is as long
	// as data.
	info, err := root.Lstat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(data)) ||
		!samePerm(filepath.Join(root.Name(), rel), info.Mode().Perm(), mode.Perm(), readers...) {
		return false
	}
	if !uidsNameAccounts {
		uid, gid = -1, -1
	}
	if uid == -1 {
		uid = os.Geteuid()
	}
	if gid == -1 {
		gid = os.Getegid()
	}
	if gotUID, gotGID := Owner(info); gotUID != uid || gotGID != gid {
		return false
	}
	current, err := root.ReadFile(rel)
	return err == nil && bytes.Equal(current, data)
}

// parentDirMode derives the mode for directories WriteFile has to create from
// the file's own mode: the owner always gets rwx, group and other get rx only
// where the file grants them read. A 0640 state file lands in a 0750
// directory -- the ManagedDirs contract for the manager's own tree -- and a
// 0600 backup manifest in a 0700 one, instead of the flat 0755 that used to
// widen whatever the file's mode was trying to say.
func parentDirMode(mode fs.FileMode) fs.FileMode {
	dir := fs.FileMode(0o700)
	if mode&0o040 != 0 {
		dir |= 0o050
	}
	if mode&0o004 != 0 {
		dir |= 0o005
	}
	return dir
}

// MkdirAll creates a directory tree, applying mode to the directories it
// creates. Existing directories keep their permissions: `init` sets them, and
// a later `apply` has no business widening what an operator narrowed.
func MkdirAll(path string, mode fs.FileMode) error {
	created := missingAncestors(path)
	if err := os.MkdirAll(path, mode); err != nil {
		return domain.Internal(err, "cannot create directory %s", path)
	}
	// On Windows a new directory would inherit its parent's access list
	// rather than take the one its mode names. The last is the ancestor
	// that already existed.
	for _, dir := range created[:max(len(created)-1, 0)] {
		if err := applyTemplate(dir, mode, true); err != nil {
			return err
		}
	}
	return nil
}

// chmodFile sets an open file's mode, and on Windows the access list the mode
// names (RFC 0079 decision 3).
func chmodFile(f *os.File, path string, mode fs.FileMode, readers ...string) error {
	if err := f.Chmod(mode); err != nil {
		return err
	}
	return applyTemplate(path, mode, false, readers...)
}

// Chmod is os.Chmod for a file, and on Windows the access list the mode names
// (RFC 0079 decision 3).
func Chmod(path string, mode fs.FileMode) error {
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return applyTemplate(path, mode, false)
}

// ChmodDir is os.Chmod for a directory, and on Windows the access list the
// mode names.
func ChmodDir(path string, mode fs.FileMode) error {
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return applyTemplate(path, mode, true)
}

// Rename renames from over to, replacing what is there: rename(2) on Unix, and
// on Windows a rename by handle that goes over a file another process holds
// open, waiting out a sharing violation (RFC 0079 decision 29).
func Rename(from, to string) error { return replaceFile(from, to) }

// MkdirListable creates path and its missing parents at 0755 whatever the
// umask, and leaves a directory that exists as it is: the directories above a
// layout, which a Mac's Docker Desktop user lists on the way to a bind (RFC
// 0055 decision 16).
func MkdirListable(path string) error {
	created := missingAncestors(path)
	if err := MkdirAll(path, 0o755); err != nil {
		return err
	}
	// The last is the ancestor that already existed.
	for _, dir := range created[:max(len(created)-1, 0)] {
		if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // above a layout, listable by design
			return domain.Internal(err, "cannot set mode 0755 on %s", dir)
		}
	}
	return nil
}

// MkdirFresh creates path with exactly mode, refusing a path that already
// exists. Parents are created as needed with the same mode.
//
// For directories whose name is an identity -- a backup ID -- where tolerating
// an existing directory would silently merge two artifacts into one. The
// caller detects the collision with errors.Is(err, fs.ErrExist) and picks a
// different name.
func MkdirFresh(path string, mode fs.FileMode) error {
	if err := MkdirAll(filepath.Dir(path), mode); err != nil {
		return err
	}
	if err := os.Mkdir(path, mode); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return domain.Internal(err, "directory %s already exists", path)
		}
		return domain.Internal(err, "cannot create directory %s", path)
	}
	// Mkdir honours mode only modulo umask.
	if err := ChmodDir(path, mode); err != nil {
		return domain.Internal(err, "cannot set mode %04o on %s", mode.Perm(), path)
	}
	return nil
}

// MkdirExact creates a directory and enforces its mode even if it already
// exists. Used for the directories whose permissions are a security property:
// the 0700 secret render directory above all.
func MkdirExact(path string, mode fs.FileMode) error {
	if err := MkdirAll(path, mode); err != nil {
		return err
	}
	if err := ChmodDir(path, mode); err != nil {
		return domain.Internal(err, "cannot set mode %04o on %s", mode.Perm(), path)
	}
	return nil
}

// MkdirExactNoFollow is MkdirExact for a directory whose own entry sits where
// someone other than root may be able to write: on a Mac, RunDir is in
// /private/var/run, which its group can write (.telltale/logs/macos-host.md). It creates
// path if it is missing and sets the mode through a descriptor opened without
// following a link, so a link put in its place is refused rather than having
// root change the mode of whatever it names. A link swapped in for a directory
// above path is still followed: that is left to the parent's own owner.
//
// Missing parents are created at 0755, as a layout under --root needs.
func MkdirExactNoFollow(path string, mode fs.FileMode) error {
	return mkdirExactNoFollow(path, mode, -1)
}

// MkdirMineNoFollow is MkdirExactNoFollow refusing a directory this process's
// user does not own, read through the same descriptor: whoever made it could
// change what is under it.
func MkdirMineNoFollow(path string, mode fs.FileMode) error {
	return mkdirExactNoFollow(path, mode, os.Geteuid())
}

// mkdirExactNoFollow refuses a directory owner does not own, unless owner is
// negative.
func mkdirExactNoFollow(path string, mode fs.FileMode, owner int) error {
	// On the way to a bind, which a Mac's Docker Desktop user passes through
	// (RFC 0055 decision 16).
	if err := MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(path, mode); err != nil && !errors.Is(err, fs.ErrExist) {
		return domain.Internal(err, "cannot create directory %s", path)
	}
	return exactDir(path, mode, owner)
}

// mkdirAllIn makes each missing directory of rel inside root at mode, which
// the umask does not narrow: a service may pass through one to reach a secret
// file under it (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 15). One already there is left as
// it is.
func mkdirAllIn(root *os.Root, rel string, mode fs.FileMode) error {
	parts := strings.Split(filepath.Clean(rel), string(filepath.Separator))
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		cur = filepath.Join(cur, p)
		err := root.Mkdir(cur, mode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err == nil {
			err = root.Chmod(cur, mode)
		}
		if err == nil {
			err = applyTemplate(filepath.Join(root.Name(), cur), mode, true)
		}
		if err != nil {
			return domain.Internal(err, "cannot create directory %s inside %s", cur, root.Name())
		}
	}
	return nil
}

// syncDirIn fsyncs a directory so a rename survives a power loss. Without it,
// the file contents are durable but the directory entry pointing at them may
// not be.
func syncDirIn(root *os.Root, rel string) error {
	if rel == "" {
		rel = "."
	}
	d, err := root.Open(rel)
	if err != nil {
		// Not fatal: the data is written, only the ordering guarantee is
		// weakened, and failing the operation here would be worse.
		return nil
	}
	defer func() { _ = d.Close() }()
	_ = d.Sync()
	return nil
}

// OpenRoot opens a directory as a traversal-proof root.
func OpenRoot(dir string) (*os.Root, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, domain.Internal(err, "cannot open %s as a root directory", dir)
	}
	return root, nil
}

// cleanRel validates a root-relative path. os.Root would reject an escape
// anyway; catching it here produces a domain error naming the offending path
// instead of a syscall error naming a file descriptor.
func cleanRel(rel string) (string, error) {
	if rel == "" {
		return "", domain.ValidationError(domain.ErrPathEscape, "empty path")
	}
	// A rooted path, \etc say, is not absolute on Windows without a drive,
	// and still names nothing under the root.
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" || strings.HasPrefix(filepath.ToSlash(rel), "/") {
		return "", domain.ValidationError(domain.ErrPathEscape,
			"path %q must be relative to the root", rel)
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", domain.ValidationError(domain.ErrPathEscape, "path %q escapes the root", rel)
	}
	return clean, nil
}

// Exists reports whether a path exists, distinguishing "no" from "cannot
// tell". A permission error must not be reported as absence: `init` would then
// happily overwrite an installation it merely could not read.
func Exists(path string) (bool, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, domain.Internal(err, "cannot stat %s", path)
	}
}

// ReplaceSymlink atomically points link at target.
//
// A symlink cannot be rewritten in place, so it is created under a temporary
// name and renamed over the old one -- the swap that makes promoting a release
// atomic. At no instant does the link fail to exist.
func ReplaceSymlink(target, link string) error {
	dir := filepath.Dir(link)
	if err := MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(link)+".tmp-"+randomSuffix())
	if err := os.Symlink(target, tmp); err != nil {
		return domain.Internal(err, "cannot create symlink %s -> %s", tmp, target)
	}
	if err := replaceFile(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return domain.Internal(err, "cannot move symlink %s into place", link)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// ReadSymlink returns a symlink's target, or empty when the link is absent.
func ReadSymlink(link string) (string, error) {
	target, err := os.Readlink(link)
	switch {
	case err == nil:
		return target, nil
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	default:
		return "", domain.Internal(err, "cannot read symlink %s", link)
	}
}

// CheckMode verifies a path's permission bits, returning a description of the
// mismatch rather than an error -- `doctor` reports these as findings, not as
// failures of `doctor` itself. On Windows the access list compared is the one
// WriteFile gives a file read by readers.
func CheckMode(path string, want fs.FileMode, readers ...string) (ok bool, detail string, err error) {
	info, statErr := os.Stat(path)
	if statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return false, "does not exist", nil
		}
		return false, "", domain.Internal(statErr, "cannot stat %s", path)
	}
	if !info.IsDir() && want.IsDir() {
		return false, "is not a directory", nil
	}
	detail, err = modeDiffers(path, info, want, readers...)
	return detail == "", detail, err
}

// CheckOwner verifies a path's owner the way CheckMode verifies its mode. A
// want of -1 accepts any id, and Windows accepts any want, since a uid is not
// set there either: CheckMode's readers say who may read the file.
func CheckOwner(path string, wantUID, wantGID int) (ok bool, detail string, err error) {
	info, statErr := os.Stat(path)
	if statErr != nil {
		if errors.Is(statErr, fs.ErrNotExist) {
			return false, "does not exist", nil
		}
		return false, "", domain.Internal(statErr, "cannot stat %s", path)
	}
	if !uidsNameAccounts {
		return true, "", nil
	}
	uid, gid := Owner(info)
	if (wantUID != -1 && uid != wantUID) || (wantGID != -1 && gid != wantGID) {
		return false, fmt.Sprintf("owner is %d:%d, expected %s", uid, gid, ownerText(wantUID, wantGID)), nil
	}
	return true, "", nil
}

// ReplaceableByNonRoot says who other than root could replace the file at
// path, or "" when nobody could. Every entry the path passes through on its way
// to the file must be owned by root and writable by no group or other user: a
// directory someone else can write is one whose entries they can rename away
// and put back, and a link they own is one they can repoint. A group bit counts
// whatever the group, root's included, since a group can have other members,
// and a POSIX ACL granting a named user write shows as one. A sticky directory
// does not count, since there only an entry's owner may rename it. A Mac's ACL
// counts too: an entry in it that lets anyone but root replace the entry, or
// give themselves a right that does (RFC 0055 decision 23).
func ReplaceableByNonRoot(path string) (string, error) { return ReplaceableByOthers(path, 0) }

// ReplaceableByOthers is ReplaceableByNonRoot for units that run as uid: an
// entry may be owned by root or by uid, and still by nobody else and writable
// by no group or other user. A user installation's units run as its user, who
// can replace their own binary anyway (RFC 0023 row 26).
func ReplaceableByOthers(path string, uid int) (string, error) {
	return replaceableByOthersHere(path, uid)
}

// absolute makes path absolute against wd without cleaning it. `..` after a
// link is the parent of what the link names, which only the walk can know, and
// filepath.Abs would read it against the link's own directory.
func absolute(path, wd string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return strings.TrimSuffix(wd, "/") + "/" + path
}

// maxLinks is how many links one resolution may follow, the kernel's own
// limit.
const maxLinks = 40

// replaceableByOthers resolves an absolute path one entry at a time, from the
// root down as the kernel does, and judges every entry it meets: each
// directory, each link and each link's target, and the file. lstat, readlink
// and acl are the filesystem, so a test can stand one in.
func replaceableByOthers(path string, uid int, lstat func(string) (fs.FileInfo, error), readlink func(string) (string, error),
	acl func(p string, dir bool) (string, error)) (string, error) {
	judge := func(p string, info fs.FileInfo) (string, error) {
		if who := replaceableEntry(p, info, uid); who != "" {
			return who, nil
		}
		return acl(p, info.IsDir())
	}
	cur := "/"
	info, err := lstat(cur)
	if err != nil {
		return "", domain.Internal(err, "cannot stat %s", cur)
	}
	if who, err := judge(cur, info); who != "" || err != nil {
		return who, err
	}
	rest := strings.Split(path, "/")
	for links := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		info, err := lstat(next)
		if err != nil {
			return "", domain.Internal(err, "cannot stat %s", next)
		}
		if who, err := judge(next, info); who != "" || err != nil {
			return who, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		if links++; links > maxLinks {
			return "", domain.Internal(nil, "%s passes through more than %d links", path, maxLinks)
		}
		target, err := readlink(next)
		if err != nil {
			return "", domain.Internal(err, "cannot read the link %s", next)
		}
		// A relative target is read from the link's directory, which is
		// where cur still is.
		if filepath.IsAbs(target) {
			cur = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return "", nil
}

// replaceableEntry says why someone other than root and trusted could replace
// one entry, or "".
func replaceableEntry(p string, info fs.FileInfo, trusted int) string {
	uid, gid := Owner(info)
	mode := info.Mode()
	sticky := info.IsDir() && mode&os.ModeSticky != 0
	switch {
	case uid != 0 && uid != trusted && trusted == 0:
		return fmt.Sprintf("%s is owned by uid %d, not root", p, uid)
	case uid != 0 && uid != trusted:
		return fmt.Sprintf("%s is owned by uid %d, not root or uid %d", p, uid, trusted)
	case mode&os.ModeSymlink != 0:
		// A link's own mode means nothing; who can repoint it is decided
		// by its owner and its directory.
		return ""
	case mode&0o002 != 0 && !sticky:
		return fmt.Sprintf("%s is writable by every user", p)
	case mode&0o020 != 0 && !sticky:
		return fmt.Sprintf("%s is writable by group %d", p, gid)
	}
	return ""
}

func ownerText(uid, gid int) string {
	if gid == -1 {
		return fmt.Sprintf("uid %d", uid)
	}
	if uid == -1 {
		return fmt.Sprintf("gid %d", gid)
	}
	return fmt.Sprintf("%d:%d", uid, gid)
}

// RemoveAll deletes a tree, tolerating absence.
func RemoveAll(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return domain.Internal(err, "cannot remove %s", path)
	}
	return nil
}

// RemoveWithOverwrite overwrites every regular file under path before removing
// it.
//
// What this is worth depends entirely on where it runs. On tmpfs -- which is
// where the only caller puts its files -- the bytes are pages of RAM, and
// overwriting them is exactly as final as it sounds. On a journalling or
// copy-on-write filesystem it is not: the old contents may survive in a journal,
// a snapshot, or an unreferenced extent that nothing will ever hand back but
// nothing has erased either.
//
// So it is a second line rather than the first. The first is that the file is
// on tmpfs at all, and `doctor` reports a `/run` that is not.
//
// Errors overwriting are not fatal: failing to scrub is not a reason to leave
// the file in place, and removal is the part that must happen.
func RemoveWithOverwrite(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return domain.Internal(err, "cannot inspect %s", path)
	}

	if info.IsDir() {
		entries, readErr := os.ReadDir(path)
		if readErr == nil {
			for _, e := range entries {
				_ = RemoveWithOverwrite(filepath.Join(path, e.Name()))
			}
		}
		return RemoveAll(path)
	}

	if info.Mode().IsRegular() {
		_ = overwriteFile(path, info.Size())
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.Internal(err, "cannot remove %s", path)
	}
	return nil
}

// RemoveOverwritten overwrites a regular file, then removes it. Unlike
// RemoveWithOverwrite it fails rather than remove what it could not overwrite:
// for a private key the overwrite is the point, and the caller can run again.
// A file its owner made read-only is made writable first. What
// RemoveWithOverwrite says of journalling and copy-on-write filesystems holds
// here too.
func RemoveOverwritten(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return domain.Internal(err, "cannot inspect %s", path)
	}
	if !info.Mode().IsRegular() {
		return domain.Internal(nil, "%s is not a regular file", path)
	}
	if perm := info.Mode().Perm(); perm&0o200 == 0 {
		if err := os.Chmod(path, perm|0o200); err != nil {
			return domain.Internal(err, "cannot make %s writable to overwrite it", path)
		}
	}
	if err := overwriteFile(path, info.Size()); err != nil {
		return domain.Internal(err, "cannot overwrite %s", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.Internal(err, "cannot remove %s", path)
	}
	return nil
}

// overwriteFile writes zeros over a file's contents and flushes them.
func overwriteFile(path string, size int64) error {
	if size <= 0 {
		return nil
	}

	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	// A page at a time, so a large file does not become a large allocation.
	const chunk = 32 << 10
	zeros := make([]byte, chunk)
	for remaining := size; remaining > 0; {
		n := int64(chunk)
		if remaining < n {
			n = remaining
		}
		if _, err := f.Write(zeros[:n]); err != nil {
			return err
		}
		remaining -= n
	}
	return f.Sync()
}
