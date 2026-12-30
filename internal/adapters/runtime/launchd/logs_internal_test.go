package launchd

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/ports"
)

func writeLog(t *testing.T, h *host, service, body string) string {
	t.Helper()
	path := filepath.Join(h.paths.VarDir, "logs", Label("demo", service)+".log")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func readAll(t *testing.T, rc io.ReadCloser) string {
	t.Helper()
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	return string(data)
}

// Logs frames each line with its service's name, padded to the longest, and
// keeps the last Tail of each; a last line with no newline is still a line.
func TestLogsFramesEachServicesLines(t *testing.T) {
	h := newHost(t)
	h.up(t)
	writeLog(t, h, "killswitch", "k1\nk2\nk3\n")
	writeLog(t, h, "app", "a1\n\na3")

	rc, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{})
	require.NoError(t, err)
	assert.Equal(t, "killswitch | k1\nkillswitch | k2\nkillswitch | k3\napp        | a1\napp        | \napp        | a3\n",
		readAll(t, rc))

	rc, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"killswitch"}, Tail: 2})
	require.NoError(t, err)
	assert.Equal(t, "killswitch | k2\nkillswitch | k3\n", readAll(t, rc))

	long := strings.Repeat("x", 100<<10)
	writeLog(t, h, "app", long+"\n")
	rc, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}, Tail: 1})
	require.NoError(t, err)
	assert.Equal(t, "app | "+long+"\n", readAll(t, rc), "a long line is framed whole")
}

// A failed first start is taken down, and its logs are what says why: they are
// read by name and all together. Beside services that are installed, one that
// is not is read only by name, and one that never logged is refused.
func TestLogsReadsWhatAFailedFirstStartLeft(t *testing.T) {
	h := newHost(t)
	h.up(t)
	writeLog(t, h, "killswitch", "k1\n")
	writeLog(t, h, "app", "a1\n")
	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))

	rc, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}})
	require.NoError(t, err)
	assert.Equal(t, "app | a1\n", readAll(t, rc))
	rc, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{})
	require.NoError(t, err)
	assert.Equal(t, "killswitch | k1\napp        | a1\n", readAll(t, rc))

	require.NoError(t, h.r.Up(ctx, h.cfg, ports.UpOptions{Services: []string{"killswitch"}}))
	rc, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{})
	require.NoError(t, err)
	assert.Equal(t, "killswitch | k1\n", readAll(t, rc))

	require.NoError(t, os.Remove(filepath.Join(h.paths.LogsDir(), Label("demo", "app")+".log")))
	_, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}})
	require.ErrorContains(t, err, `no launchd service "app"`)
}

// A secret anywhere in a long line is scrubbed by the stream filter, which
// matches whole lines: a line split into frames would put a newline and a
// frame inside it, and neither half would match.
func TestLogsKeepALongLineWholeForTheFilter(t *testing.T) {
	h := newHost(t)
	h.up(t)
	writeLog(t, h, "app", strings.Repeat("x", (16<<10)-3)+"s3cretTOKEN\n")
	rc, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}})
	require.NoError(t, err)
	redactor := logging.NewRedactor()
	redactor.Register("s3cretTOKEN")
	out := readAll(t, redactor.Stream(rc))
	assert.NotContains(t, out, "s3c")
	assert.NotContains(t, out, "TOKEN")
	assert.Equal(t, 1, strings.Count(out, "\n"))
}

// A followed stream gives what each file gains, reads a rotated file from its
// start, and ends when its reader is closed.
func TestLogsFollow(t *testing.T) {
	h := newHost(t)
	h.up(t)
	path := writeLog(t, h, "app", "a1\n")
	// Bounded, so a line that never comes fails the test rather than hang it:
	// the stream ends with the context.
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rc, err := h.r.Logs(bounded, h.cfg, ports.LogOptions{Services: []string{"app"}, Follow: true})
	require.NoError(t, err)
	lines := bufio.NewScanner(rc)
	next := func() string {
		t.Helper()
		require.True(t, lines.Scan())
		return lines.Text()
	}
	assert.Equal(t, "app | a1", next())

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = f.WriteString("a2 partial")
	require.NoError(t, err)
	time.Sleep(20 * time.Millisecond)
	_, err = f.WriteString(" done\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	assert.Equal(t, "app | a2 partial done", next(), "a line is framed once it ends")

	require.NoError(t, os.WriteFile(path, []byte("r\n"), 0o600))
	assert.Equal(t, "app | r", next(), "a rotated file is read from its start")

	require.NoError(t, rc.Close())
	assert.False(t, lines.Scan())
}

// launchd keeps no instant with a line, so asking for one is refused.
func TestLogsRefusesInstants(t *testing.T) {
	h := newHost(t)
	h.up(t)
	_, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{Timestamps: true})
	require.ErrorIs(t, err, domain.ErrUnsupported)
	_, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Since: time.Now()})
	require.ErrorIs(t, err, domain.ErrUnsupported)
	_, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"nope"}})
	require.ErrorContains(t, err, `no launchd service "nope"`)
}

// A followed log moved aside and replaced by a longer one is read from the
// replacement's start, not from where the old one was read to.
func TestLogsFollowAReplacedFile(t *testing.T) {
	h := newHost(t)
	h.up(t)
	h.r.poll = 50 * time.Millisecond
	path := writeLog(t, h, "app", "a1\n")
	// Bounded, so a line that never comes fails the test rather than hang it:
	// the stream ends with the context.
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rc, err := h.r.Logs(bounded, h.cfg, ports.LogOptions{Services: []string{"app"}, Follow: true})
	require.NoError(t, err)
	defer func() { _ = rc.Close() }()
	lines := bufio.NewScanner(rc)
	require.True(t, lines.Scan())
	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte("new1\nnew2\n"), 0o600))
	require.True(t, lines.Scan())
	assert.Equal(t, "app | new1", lines.Text())
}

// A file truncated in place while a long line in it was still being written
// is read again from its start, even when it is cut to more than was framed
// and less than was searched.
func TestLogsFollowAFileTruncatedUnderALongLine(t *testing.T) {
	h := newHost(t)
	h.up(t)
	h.r.poll = 50 * time.Millisecond
	path := writeLog(t, h, "app", "a1\n"+strings.Repeat("y", 16<<10+10)) // longer than the frame reads at once
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rc, err := h.r.Logs(bounded, h.cfg, ports.LogOptions{Services: []string{"app"}, Follow: true})
	require.NoError(t, err)
	defer func() { _ = rc.Close() }()
	lines := bufio.NewScanner(rc)
	require.True(t, lines.Scan())
	require.Equal(t, "app | a1", lines.Text())

	// Once the stream has searched the long line to its end, the new lines
	// first, then the cut, so no read sees the file empty.
	time.Sleep(4 * h.r.poll)
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteAt([]byte("b1\nb2\n"), 0)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(6))
	require.NoError(t, f.Close())
	require.True(t, lines.Scan(), "the stream stalled")
	assert.Equal(t, "app | b1", lines.Text())
}
