package atomicfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/domain"
)

// uidsNameAccounts: a uid names no account on Windows, so an owner given as
// one is neither set nor compared (RFC 0079 decision 4).
const uidsNameAccounts = false

// samePerm compares a file at path with the mode it should have: the
// read-only attribute, all Go shows of a mode on Windows, and the access list
// the mode names, so a file whose list was widened is written again.
func samePerm(path string, got, want fs.FileMode, readers ...string) bool {
	if (got&0o200 == 0) != (want&0o200 == 0) {
		return false
	}
	_, detail, err := CheckMode(path, want, readers...)
	return err == nil && detail == ""
}

// Owner is -1 for each: a Windows file has an owner SID, not a uid.
func Owner(fs.FileInfo) (uid, gid int) { return -1, -1 }

// exactDir refuses a directory that is a link or another reparse point, and
// gives it the access list its mode names through the handle it checked (RFC
// 0079 decision 3). A uid owns nothing here.
func exactDir(path string, mode fs.FileMode, _ int) error {
	h, err := openNoFollow(path, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return domain.Internal(err, "%s is not a directory, or is a link", path)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return domain.Internal(err, "cannot stat %s", path)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return domain.Internal(nil, "%s is not a directory, or is a link", path)
	}
	dacl, err := templateACL(path, mode, true)
	if err != nil {
		return err
	}
	if err := windows.SetSecurityInfo(h, windows.SE_FILE_OBJECT, setProtectedDACL, nil, nil, dacl, nil); err != nil {
		return domain.Internal(err, "cannot set the access list of %s", path)
	}
	return nil
}

// openNoFollow opens path itself, a link or junction included, rather than
// what it names.
func openNoFollow(path string, access, flags uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, flags|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

// Replacing renames retry while somebody holds the file without sharing
// delete, an antivirus scanner most often: 20 attempts 50 ms apart, which
// S1 and S2 measured getting through once the holder let go (RFC 0079
// decision 29, §9).
const (
	replaceAttempts = 20
	replaceWait     = 50 * time.Millisecond
)

// replaceFile renames from over to by handle, with POSIX semantics: it
// replaces a file or a link that another process holds open, as rename(2)
// does, where MoveFileEx refuses it with an error no retry can tell from a
// real refusal (RFC 0079 decision 29). Only a sharing violation is retried.
func replaceFile(from, to string) error {
	var err error
	for range replaceAttempts {
		if err = renameByHandle(from, to); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			break
		}
		time.Sleep(replaceWait)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// renameIn replaces to with from inside root by the rename by handle and its
// retry. os.Root's rename goes over neither a read-only file, which a 0400
// rendered secret is, nor one held open past a sharing violation (RFC 0079
// decision 29). Both names were made by root's own calls and are cleaned, so
// joined to its directory they name what it opened.
//
// ponytail: a junction swapped in for root's directory itself is followed;
// only SYSTEM and Administrators can write the trees this renders into, so
// renaming relative to root's handle waits for os.Root to expose one.
func renameIn(root *os.Root, from, to string) error {
	return replaceFile(filepath.Join(root.Name(), from), filepath.Join(root.Name(), to))
}

// fileRenameInfo is FILE_RENAME_INFO, followed in memory by the new name.
type fileRenameInfo struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// renameFlags replace what is there, as POSIX does, and a read-only file
// too: a mode of 0400 sets that attribute on Windows.
const renameFlags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS |
	windows.FILE_RENAME_IGNORE_READONLY_ATTRIBUTE

func renameByHandle(from, to string) error {
	h, err := openNoFollow(from, windows.DELETE|windows.SYNCHRONIZE, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	// The new name is resolved from the volume's root, not the process's
	// directory: it must be a full path.
	if to, err = filepath.Abs(to); err != nil {
		return err
	}
	name, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	nameBytes := (len(name) - 1) * 2
	size := int(unsafe.Offsetof(fileRenameInfo{}.FileName)) + nameBytes + 2
	buf := make([]byte, size)
	info := (*fileRenameInfo)(unsafe.Pointer(&buf[0])) //nolint:gosec // FILE_RENAME_INFO laid over its buffer
	info.Flags = renameFlags
	info.FileNameLength = uint32(nameBytes)                                                       //nolint:gosec // a path's length
	copy(unsafe.Slice(&info.FileName[0], len(name)), name)                                        //nolint:gosec // the name follows the structure in its buffer
	return windows.SetFileInformationByHandle(h, windows.FileRenameInfoEx, &buf[0], uint32(size)) //nolint:gosec // the buffer's length
}

// available is the space GetDiskFreeSpaceEx gives this process's user on the
// volume holding path, quotas counted.
func available(path string) (int64, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	if _, err := os.Stat(path); err != nil {
		return 0, err
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(name, &free, &total, &totalFree); err != nil {
		return 0, err
	}
	return int64(free), nil //nolint:gosec // a volume's free bytes fit
}

// Writable reports whether this process may create entries in dir. Windows
// has no access(2) that reads an ACL as the process would, so a file is
// created there and removed.
func Writable(dir string) error {
	f, err := os.CreateTemp(dir, ".morzer-writable-*")
	if err != nil {
		return err
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// openToSync opens path for FlushFileBuffers, which needs write access.
func openToSync(path string) (*os.File, error) { return os.OpenFile(path, os.O_RDWR, 0) }

// HeldOpen reports whether err is Windows refusing a file another handle
// holds without sharing what was asked, as a scanner's can.
func HeldOpen(err error) bool { return errors.Is(err, windows.ERROR_SHARING_VIOLATION) }
