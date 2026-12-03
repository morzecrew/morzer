package gitrepo

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
)

// varint is a delta header size, as git writes one.
func varint(n uint64) []byte {
	var out []byte
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n == 0 {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

// A delta that says it produces more than the budget is refused before it is
// applied, so a few bytes on the wire cannot claim gigabytes (decision 14).
func TestADeltaClaimingMoreThanTheBudgetIsRefusedBeforeItIsApplied(t *testing.T) {
	base := rawObject{typ: plumbing.BlobObject, data: []byte("base")}
	delta := append(varint(uint64(len(base.data))), varint(1<<40)...)
	delta = append(delta, 0x90, 0x10) // copy: never reached

	_, err := applyDelta(&budget{left: MaxInflatedBytes}, base, delta)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a delta claiming a terabyte was not refused as too large: %v", err)
	}
}

// A delta whose header does not read is refused, not taken as size zero.
func TestADeltaWhoseHeaderDoesNotReadIsRefused(t *testing.T) {
	base := rawObject{typ: plumbing.BlobObject, data: []byte("base")}
	if _, err := applyDelta(&budget{left: MaxInflatedBytes}, base, []byte{0x84}); err == nil {
		t.Fatal("a delta with a truncated header was applied")
	}
}

// A delta under the per-object cap but over what is left of the pack's
// budget is refused as well.
func TestADeltaPastWhatIsLeftOfTheBudgetIsRefused(t *testing.T) {
	base := rawObject{typ: plumbing.BlobObject, data: []byte("base")}
	delta := append(varint(uint64(len(base.data))), varint(1000)...)
	delta = append(delta, 0x90, 0x10)
	if _, err := applyDelta(&budget{left: 10}, base, delta); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("a delta past the budget left was not refused as too large: %v", err)
	}
}

// Only a flush ends an answer: a delimiter or a response end where the
// answer should end is a protocol error, not an absent ref.
func TestAnAnswerEndedByOtherThanAFlushIsRefused(t *testing.T) {
	name := plumbing.ReferenceName("refs/heads/state/demo/inst_01")
	for _, end := range []string{"0001", "0002"} {
		if _, err := findV2(newPktReader(strings.NewReader(end)), name); err == nil {
			t.Errorf("an ls-refs answer ended by %s read as an absent ref", end)
		}
		if _, err := findV0(newPktReader(strings.NewReader(end)), []byte("x"), pktData, name); err == nil {
			t.Errorf("an advertisement ended by %s was accepted", end)
		}
	}
	tip, err := findV2(newPktReader(strings.NewReader("0000")), name)
	if err != nil || !tip.IsZero() {
		t.Errorf("an empty answer ended by a flush: %v, %v", tip, err)
	}
}
