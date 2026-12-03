package gitrepo

import (
	"errors"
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
