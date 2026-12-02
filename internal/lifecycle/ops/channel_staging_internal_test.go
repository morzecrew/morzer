package ops

import (
	"context"
	"fmt"
	"io/fs"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// A staging failure is recorded as a refusal only when it is the artifact's;
// the transport's and this machine's are returned and fetched again (#502).
func TestOnlyTheArtifactsFailuresAreRecordedAsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		transient bool
	}{
		{name: "a registry that cannot be reached", err: domain.RuntimeError(nil, "cannot reach the bundle layer"), transient: true},
		{name: "retries spent on one", err: domain.ValidationError(domain.RuntimeError(nil, "the download failed"), "cannot download after 3 attempts"), transient: true},
		{name: "a store this machine cannot write", err: domain.InstallationError(nil, "cannot write the release store"), transient: true},
		{name: "this machine's own failure", err: domain.Internal(nil, "cannot create the download file"), transient: true},
		{name: "a context that ended", err: fmt.Errorf("fetch: %w", context.DeadlineExceeded), transient: true},
		{name: "a cancelled one", err: fmt.Errorf("fetch: %w", context.Canceled), transient: true},
		{name: "a download cancelled in its retry backoff", err: domain.Interrupted("download of x was cancelled"), transient: true},
		{name: "a full disk while extracting", err: diskError(syscall.ENOSPC), transient: true},
		{name: "a quota spent while extracting", err: diskError(syscall.EDQUOT), transient: true},
		{name: "a read-only store", err: diskError(syscall.EROFS), transient: true},
		{name: "a disk that failed", err: diskError(syscall.EIO), transient: true},
		{name: "a file the bundle does not have", err: diskError(syscall.ENOENT)},
		{name: "a signature that does not verify", err: domain.ValidationError(nil, "the signature does not verify")},
		{name: "a digest that does not match", err: domain.ValidationError(domain.ErrDigestMismatch, "the channel published 1.3.0 again")},
		{name: "a release the registry does not have", err: domain.ValidationError(domain.ErrReleaseNotFound, "no artifact")},
		{name: "access refused", err: domain.ValidationError(nil, "access was refused")},
		{name: "an index that names another release", err: domain.ValidationError(errIndexDisagrees, "the index names 1.2.9")},
		{name: "a kind nobody listed", err: fmt.Errorf("something else")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.transient, transientStaging(tc.err))
		})
	}
}

// diskError is a failure to write an extracted file, as atomicfs wraps one.
func diskError(errno syscall.Errno) error {
	return domain.ValidationError(&fs.PathError{Op: "write", Path: "manifest.yaml", Err: errno},
		"cannot write %q from the archive", "manifest.yaml")
}
