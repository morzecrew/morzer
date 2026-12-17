package atomicfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
)

// asideName is where SwapDirs puts b while a comes in. It is fixed by b, so a
// run of the step after a crash finds it (RFC 0079 decision 27).
func asideName(b string) string {
	return filepath.Join(filepath.Dir(b), ".placing-"+filepath.Base(b))
}

// SwapDirs exchanges a and b with three renames, since NTFS has no atomic
// exchange (RFC 0079 decisions 19 and 27): b goes aside, a comes in, and what
// was b goes to a. A first rename that fails moves nothing, which is how a
// repair is refused while a running process holds a file in b open. A second
// that fails puts b back before it returns. Between the two, b is missing; a
// crash there is undone by RecoverSwap when the step runs again.
func SwapDirs(a, b string) error {
	aside := asideName(b)
	if err := replaceFile(b, aside); err != nil {
		return domain.Preflight(err, "cannot move %s aside, so nothing has moved: a running process may hold a file in it open", b).
			WithHint("stop the installation's services, then run the command again")
	}
	if err := replaceFile(a, b); err != nil {
		if back := replaceFile(aside, b); back != nil {
			return domain.Internal(errors.Join(err, back),
				"cannot move %s into place, nor %s back from %s; running the command again puts it back", a, b, aside)
		}
		return domain.Internal(err, "cannot move %s into place at %s, which is back as it was", a, b)
	}
	if err := replaceFile(aside, a); err != nil {
		return domain.Internal(err, "placed %s, but cannot move what it replaced from %s to %s", b, aside, a)
	}
	return nil
}

// RecoverSwap undoes what a crash during SwapDirs left at b, before anything
// else reads b: with b missing, the tree set aside is put back, so b names a
// whole release again; with b in place, the tree it replaced is kept beside
// it as a repair keeps one, never removed, since something may run from it.
func RecoverSwap(b string) (kept string, err error) {
	aside := asideName(b)
	if _, err := os.Lstat(aside); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", domain.Internal(err, "cannot read %s", aside)
	}
	if _, err := os.Lstat(b); errors.Is(err, fs.ErrNotExist) {
		if err := replaceFile(aside, b); err != nil {
			return "", domain.Internal(err, "cannot put %s back from %s", b, aside)
		}
		return "", nil
	} else if err != nil {
		return "", domain.Internal(err, "cannot read %s", b)
	}
	kept = filepath.Join(filepath.Dir(b), fmt.Sprintf(".staging-debris-%d", time.Now().UnixNano()))
	if err := replaceFile(aside, kept); err != nil {
		return "", domain.Internal(err, "cannot keep %s at %s", aside, kept)
	}
	return kept, nil
}
