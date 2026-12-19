package exec

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// A value that overlaps itself, read on and on, is scrubbed as it goes: what
// the reader holds back stays shorter than the value, so a stream of any
// length is read in bounded memory.
func TestRedactReaderHoldsBackLessThanAValue(t *testing.T) {
	zeros := strings.Repeat("0", 1<<20)
	src := &probe{src: strings.NewReader(zeros)}
	x, ok := RedactReader([]string{"000000"}, src).(*redactReader)
	require.True(t, ok)
	most := 0
	src.check = func() { most = max(most, len(x.raw)) }
	got, err := io.ReadAll(x)
	require.NoError(t, err)
	assert.LessOrEqual(t, most, x.keep, "the reader held back what it had scrubbed")
	assert.Equal(t, strings.Repeat(domain.Redacted, (1<<20)/6)+strings.Repeat("0", (1<<20)%6), string(got))
}

// probe reads src 4 KiB at a time, calling check before each read.
type probe struct {
	src   io.Reader
	check func()
}

func (p *probe) Read(b []byte) (int, error) {
	p.check()
	return p.src.Read(b[:min(len(b), 4096)])
}
