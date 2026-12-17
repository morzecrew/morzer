package atomicfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/domain"
)

// dirHandle is an open directory the descent starts from: a handle.
type dirHandle = windows.Handle

func closeDir(dir dirHandle) { _ = windows.CloseHandle(dir) }

// openDirNoFollow opens a directory, refusing it if it is a link or another
// reparse point, as O_NOFOLLOW refuses a symlink on the last component.
func openDirNoFollow(dir string) (dirHandle, error) {
	h, err := openNoFollow(dir, windows.FILE_LIST_DIRECTORY|windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return 0, err
	}
	if err := refuseReparse(h, true); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

// openFileNoFollow opens rel beneath an open directory, refusing a link or
// junction at every component, as the POSIX descent does with openat. Each
// component is opened relative to its parent's handle, with
// FILE_OPEN_REPARSE_POINT, so nothing between the walk and the open is
// followed (RFC 0079 §5.3).
func openFileNoFollow(dir dirHandle, rel string) (*os.File, error) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	current, opened := dir, false
	defer func() {
		if opened {
			_ = windows.CloseHandle(current)
		}
	}()
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, domain.ValidationError(nil, "bundle path %q cannot be resolved safely", rel)
		}
		last := i == len(parts)-1
		next, err := openAt(current, part, last)
		if err != nil {
			return nil, err
		}
		if err := refuseReparse(next, !last); err != nil {
			_ = windows.CloseHandle(next)
			return nil, err
		}
		if last {
			return os.NewFile(uintptr(next), rel), nil
		}
		if opened {
			_ = windows.CloseHandle(current)
		}
		current, opened = next, true
	}
	return nil, domain.ValidationError(nil, "bundle path %q cannot be resolved safely", rel)
}

// openAt opens name inside dir without following it: a directory to descend
// into, or the file to read.
func openAt(dir windows.Handle, name string, file bool) (windows.Handle, error) {
	uname, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{RootDirectory: dir, ObjectName: uname, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	access := uint32(windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	options := uint32(windows.FILE_DIRECTORY_FILE)
	if file {
		access = windows.FILE_GENERIC_READ
		options = windows.FILE_NON_DIRECTORY_FILE
	}
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &oa, &iosb, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if status, ok := err.(windows.NTStatus); ok { //nolint:errorlint // NtCreateFile returns the status itself
		return 0, status.Errno()
	}
	return h, err
}

// refuseReparse refuses a handle that is a link, a junction or another
// reparse point, and one that is not the kind asked for.
func refuseReparse(h windows.Handle, dir bool) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%w: a reparse point", errSymlinkComponent)
	}
	if isDir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0; isDir != dir {
		return windows.ERROR_DIRECTORY
	}
	return nil
}
