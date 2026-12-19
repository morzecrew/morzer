package exec_test

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
)

// A stream is scrubbed as Redact scrubs it whole, however its reads split a
// value: one byte at a time, a value of several lines, a shorter value inside
// a longer one, and a value that ends the stream.
func TestRedactReaderScrubsWhateverTheReadsSplit(t *testing.T) {
	values := []string{"credential-one\n\ncredential-two", "credential-one", "credential-two", "another-secret"}
	text := "a credential-one\n\ncredential-two b\ncredential-two another-secret\nend another-secret"
	r := domain.Redacted
	assert.Equal(t, "a "+r+" b\n"+r+" "+r+"\nend "+r, exec.Redact(values, text))
	for name, rd := range map[string]io.Reader{
		"whole":       strings.NewReader(text),
		"byte a time": iotest.OneByteReader(strings.NewReader(text)),
		"half a time": iotest.HalfReader(strings.NewReader(text)),
	} {
		got, err := io.ReadAll(exec.RedactReader(values, rd))
		require.NoError(t, err, name)
		assert.Equal(t, exec.Redact(values, text), string(got), name)
	}
}

// Values that overlap, the shorter one first, leave no part of either: what
// any value covers is scrubbed, as one placeholder where they run together.
func TestRedactReaderScrubsOverlappingValues(t *testing.T) {
	values := []string{"abcdef", "defghijklmnop"}
	for name, rd := range map[string]io.Reader{
		"whole":       strings.NewReader("x abcdefghijklmnop y"),
		"byte a time": iotest.OneByteReader(strings.NewReader("x abcdefghijklmnop y")),
	} {
		got, err := io.ReadAll(exec.RedactReader(values, rd))
		require.NoError(t, err, name)
		assert.Equal(t, "x "+domain.Redacted+" y", string(got), name)
	}
}

// With nothing to scrub, the stream is read as it is.
func TestRedactReaderWithNothingToScrub(t *testing.T) {
	rd := strings.NewReader("as it is")
	assert.Same(t, rd, exec.RedactReader(nil, rd))
}
