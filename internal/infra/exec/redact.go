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

// RedactReader is rd scrubbed of values as it is read, by Redact's rules, so
// what is cut, split into lines or dropped afterwards was scrubbed whole
// first. It holds back no more than a value could still be completing, and
// never a value it has whole.
func RedactReader(values []string, rd io.Reader) io.Reader {
	r := newRedactor(values)
	if len(r.values) == 0 {
		return rd
	}
	return &redactReader{r: r, src: rd, keep: len(r.values[0]) - 1}
}

type redactReader struct {
	r        *redactor
	src      io.Reader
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

// fill reads on, and scrubs what no value read later could still complete:
// all of it once the source has ended.
func (x *redactReader) fill() error {
	buf := make([]byte, 32<<10)
	n, err := x.src.Read(buf)
	x.raw = append(x.raw, buf[:n]...)
	split := len(x.raw)
	if err == nil {
		split = max(len(x.raw)-x.keep, 0)
		// A value read whole across the split is held back whole.
		for moved := true; moved; {
			moved = false
			for _, v := range x.r.values {
				from := max(split-len(v)+1, 0)
				if i := bytes.Index(x.raw[from:], []byte(v)); i >= 0 && from+i < split {
					split, moved = from+i, true
				}
			}
		}
	}
	x.out = []byte(x.r.string(string(x.raw[:split])))
	x.raw = append([]byte(nil), x.raw[split:]...)
	return err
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
