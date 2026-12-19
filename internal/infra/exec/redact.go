package exec

import (
	"bytes"
	"io"
	"sort"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// minRedactLength is the shortest value worth scrubbing. Redacting a
// three-character value would replace common substrings throughout a log,
// destroying its readability while protecting nothing an attacker could not
// guess anyway.
//
// The same number bounds what the manager will generate -- see
// domain.MinRedactableLength -- so a generated secret is never below the floor
// of the thing that keeps it out of the logs.
const minRedactLength = domain.MinRedactableLength

// redactor replaces known secret values with a placeholder.
//
// This is defence in depth, not the primary control. Secrets are supposed to
// reach tools as files; this catches the case where one nonetheless appears in
// a tool's own output -- a database URL echoed in a connection error, say.
type redactor struct {
	values []string
}

func newRedactor(values []string) *redactor {
	seen := make(map[string]bool, len(values))
	kept := make([]string, 0, len(values))
	for _, v := range values {
		if len(v) < minRedactLength || seen[v] {
			continue
		}
		seen[v] = true
		kept = append(kept, v)
	}
	// Longest first: a short secret that is a substring of a long one must
	// not chop the long one into fragments that then fail to match.
	sort.Slice(kept, func(i, j int) bool { return len(kept[i]) > len(kept[j]) })
	return &redactor{values: kept}
}

// Redact scrubs values from s by the runner's own rules, for output that
// reaches an error without passing through Run.
func Redact(values []string, s string) string { return newRedactor(values).string(s) }

// RedactReader is rd scrubbed of values as it is read, so what is cut,
// split into lines or dropped afterwards was scrubbed whole first. It scrubs
// from left to right, the longest value first where several begin, and
// holds back only what is shorter than a value, which a value read later
// could still be completing; a value split across reads is matched whole.
func RedactReader(values []string, rd io.Reader) io.Reader {
	r := newRedactor(values)
	if len(r.values) == 0 {
		return rd
	}
	x := &redactReader{src: rd, keep: len(r.values[0]) - 1}
	for _, v := range r.values {
		x.values = append(x.values, []byte(v))
	}
	return x
}

type redactReader struct {
	src      io.Reader
	values   [][]byte // longest first
	keep     int
	raw, out []byte
	err      error
}

func (x *redactReader) Read(p []byte) (int, error) {
	for len(x.out) == 0 {
		if x.err != nil {
			return 0, x.err
		}
		x.err = x.fill()
	}
	n := copy(p, x.out)
	x.out = x.out[n:]
	return n, nil
}

// fill reads on and scrubs each byte no value read later could still begin
// at: all of them once the source has ended.
func (x *redactReader) fill() error {
	buf := make([]byte, 32<<10)
	n, err := x.src.Read(buf)
	x.raw = append(x.raw, buf[:n]...)
	end := len(x.raw)
	if err == nil {
		end -= x.keep
	}
	out := make([]byte, 0, len(x.raw))
	i := 0
	for i < end {
		if v := x.at(x.raw[i:]); v > 0 {
			out = append(out, domain.Redacted...)
			i += v
			continue
		}
		out = append(out, x.raw[i])
		i++
	}
	x.out = out
	x.raw = append([]byte(nil), x.raw[i:]...)
	return err
}

// at is the length of the longest value b begins with, or 0.
func (x *redactReader) at(b []byte) int {
	for _, v := range x.values {
		if bytes.HasPrefix(b, v) {
			return len(v)
		}
	}
	return 0
}

func (r *redactor) string(s string) string {
	if len(r.values) == 0 || s == "" {
		return s
	}
	for _, v := range r.values {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, domain.Redacted)
		}
	}
	return s
}

func (r *redactor) strings(in []string) []string {
	if len(r.values) == 0 {
		return in
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = r.string(s)
	}
	return out
}
