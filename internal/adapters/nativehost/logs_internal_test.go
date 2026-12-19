package nativehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// A long line still being written is framed once its newline is there, whole,
// and not before; a flush frames it as it stands.
func TestFrameWaitsForTheEndOfALongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	long := strings.Repeat("y", bufSize+10)
	require.NoError(t, os.WriteFile(path, []byte("a\n"+long), 0o600))
	var b strings.Builder
	at, scanned, err := framer{w: &b, width: 3, cut: Logs{}.cutter(ports.LogOptions{})}.frame(path, 0, 0, "app", false)
	require.NoError(t, err)
	assert.Equal(t, "app | a\n", b.String())
	assert.Equal(t, int64(2+len(long)), scanned, "searched to the end, so not searched again")

	b.Reset()
	_, _, err = framer{w: &b, width: 3, cut: Logs{}.cutter(ports.LogOptions{})}.frame(path, at, scanned, "app", true)
	require.NoError(t, err)
	assert.Equal(t, "app | "+long+"\n", b.String())

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("z\nb\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	b.Reset()
	_, scanned, err = framer{w: &b, width: 3, cut: Logs{}.cutter(ports.LogOptions{})}.frame(path, at, scanned, "app", false)
	require.NoError(t, err)
	assert.Equal(t, "app | "+long+"z\napp | b\n", b.String(), "found from where the search stopped")
	assert.Zero(t, scanned)
}

// A stream is read in bounded memory: its head up to the runner's bound, and
// each of its last lines up to LineLimit.
func TestReadStreamIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	long := strings.Repeat("x", 3*LineLimit)
	require.NoError(t, os.WriteFile(path, []byte("a\n\n"+long+"\nlast"), 0o600))
	text, tail, cut := ReadStream(path, nil)
	assert.False(t, cut)
	assert.Equal(t, "a\n\n"+long+"\nlast", text)
	assert.Equal(t, []string{"a", long[:LineLimit], "last"}, tail)

	text, tail, cut = ReadStream(filepath.Join(t.TempDir(), "missing"), nil)
	assert.Empty(t, text)
	assert.Empty(t, tail)
	assert.False(t, cut)
}

// A value is scrubbed before a bound cuts the stream: a line LineLimit
// cuts, or a head the runner's bound cuts, keeps no part of it.
func TestReadStreamScrubsBeforeABoundCuts(t *testing.T) {
	secret := "example-secret-value"
	path := filepath.Join(t.TempDir(), "out")
	cut := strings.Repeat("p", LineLimit-3) + secret + "\n" // the bound falls inside the value
	whole := "token " + secret + " in a short line\n"
	require.NoError(t, os.WriteFile(path, []byte(cut+whole), 0o600))
	text, tail, _ := ReadStream(path, []string{secret})
	require.Len(t, tail, 2)
	assert.Len(t, tail[0], LineLimit)
	assert.NotContains(t, tail[0], "example")
	assert.Equal(t, "token "+domain.Redacted+" in a short line", tail[1])
	assert.NotContains(t, text, "example")

	big := strings.Repeat("q", exec.DefaultMaxCapture-5) + secret + "\n"
	require.NoError(t, os.WriteFile(path, []byte(big), 0o600))
	text, _, truncated := ReadStream(path, []string{secret})
	assert.True(t, truncated)
	assert.Len(t, text, exec.DefaultMaxCapture)
	assert.NotContains(t, text, "example", "the head keeps a part of the value")
}

// A stamped log gives each line's instant only when asked, drops the lines
// before Since, and keeps a line with no instant as it is, long or short.
func TestStampedLogsGiveTheirInstants(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("z", bufSize+10)
	body := "2026-12-19T10:00:00Z early\n" +
		"no instant here\n" +
		"2026-12-19T10:00:05Z late\n" +
		"2026-12-19T10:00:06Z " + long + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.log"), []byte(body), 0o600))
	l := Logs{Path: func(s string) string { return filepath.Join(dir, s+".log") }, Stamped: true}
	read := func(opts ports.LogOptions) string {
		var b strings.Builder
		require.NoError(t, l.stream(t.Context(), []string{"app"}, 3, opts, &b))
		return b.String()
	}
	assert.Equal(t, "app | early\napp | no instant here\napp | late\napp | "+long+"\n", read(ports.LogOptions{}))
	since := ports.LogOptions{Since: time.Date(2026, 12, 19, 10, 0, 5, 0, time.UTC), Timestamps: true}
	assert.Equal(t, "app | no instant here\napp | 2026-12-19T10:00:05Z late\napp | 2026-12-19T10:00:06Z "+long+"\n",
		read(since))
}

// A value of several lines is scrubbed whole before a shorter value can
// change one of its lines.
func TestReadOutputScrubsAValueOfSeveralLines(t *testing.T) {
	dir := t.TempDir()
	out, errs := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	require.NoError(t, os.WriteFile(out, []byte("before\ncredential-one\ncredential-two\nafter\n"), 0o600))
	require.NoError(t, os.WriteFile(errs, nil, 0o600))
	got := ReadOutput(out, errs, []string{"credential-one\ncredential-two", "credential-two"})
	assert.Equal(t, "before\n"+domain.Redacted+"\nafter", got.Output)
	assert.NotContains(t, got.Stdout, "credential-one")
}

// A value is scrubbed as written, before a blank line is dropped or the last
// lines are counted: one holding a blank line, or begun before the lines
// kept, leaves nothing of itself.
func TestReadOutputScrubsBeforeItKeepsLines(t *testing.T) {
	dir := t.TempDir()
	out, errs := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	require.NoError(t, os.WriteFile(errs, nil, 0o600))
	require.NoError(t, os.WriteFile(out, []byte("before\ncredential-one\n\ncredential-two\nafter\n"), 0o600))
	got := ReadOutput(out, errs, []string{"credential-one\n\ncredential-two"})
	assert.Equal(t, "before\n"+domain.Redacted+"\nafter", got.Output)

	long := "credential-start\n" + strings.Repeat("middle-of-the-value\n", OutputTailLines) + "credential-end"
	require.NoError(t, os.WriteFile(out, []byte("before\n"+long+"\nafter\n"), 0o600))
	got = ReadOutput(out, errs, []string{long})
	assert.Equal(t, "before\n"+domain.Redacted+"\nafter", got.Output)
}

// A value of several lines that one stream begins and the other ends is
// scrubbed where the two meet in Output.
func TestReadOutputScrubsAValueTheStreamsShare(t *testing.T) {
	dir := t.TempDir()
	out, errs := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	require.NoError(t, os.WriteFile(out, []byte("credential-one\n"), 0o600))
	require.NoError(t, os.WriteFile(errs, []byte("credential-two\n"), 0o600))
	got := ReadOutput(out, errs, []string{"credential-one\ncredential-two"})
	assert.Equal(t, domain.Redacted, got.Output)
}

// The tail the streams share is scrubbed before it is counted down, and of
// every byte any value covers: a value the count would cut, and values that
// overlap across the streams, leave nothing.
func TestReadOutputScrubsTheSharedTailWhole(t *testing.T) {
	dir := t.TempDir()
	out, errs := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	values := []string{"first-secret-prefix\nsecond", "prefix\nsecond-secret-very-long-suffix"}
	require.NoError(t, os.WriteFile(out, []byte("first-secret-prefix\n"), 0o600))
	require.NoError(t, os.WriteFile(errs, []byte("second-secret-very-long-suffix\n"), 0o600))
	assert.Equal(t, domain.Redacted, ReadOutput(out, errs, values).Output)

	lines := strings.Repeat("line\n", OutputTailLines-1)
	require.NoError(t, os.WriteFile(out, []byte(lines+"credential-one\n"), 0o600))
	require.NoError(t, os.WriteFile(errs, []byte("credential-two\n"+lines), 0o600))
	got := ReadOutput(out, errs, []string{"credential-one\ncredential-two"}).Output
	assert.NotContains(t, got, "credential")
	assert.Len(t, strings.Split(got, "\n"), OutputTailLines)
}
