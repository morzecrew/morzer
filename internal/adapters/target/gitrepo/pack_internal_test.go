package gitrepo

import (
	"errors"
	"strconv"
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

// A listing splits a batch past a bound until the one ref past it stands
// alone, reads the rest, and once what it keeps passes its limit reads every
// ref left as too large without fetching it (decision 17).
func TestAListingSplitsAroundAnOversizedRefAndStopsAtItsLimit(t *testing.T) {
	var names []plumbing.ReferenceName
	for _, id := range []string{"a", "b", "c", "d", "huge", "e", "f"} {
		names = append(names, plumbing.ReferenceName("refs/heads/fleet/demo/"+id))
	}
	var fetched []string
	fetch := func(batch []plumbing.ReferenceName) (map[plumbing.ReferenceName]*snapshot, error) {
		out := map[plumbing.ReferenceName]*snapshot{}
		for _, n := range batch {
			if strings.HasSuffix(n.String(), "/huge") {
				return nil, ErrTooLarge
			}
			out[n] = &snapshot{files: map[string][]byte{n.String(): make([]byte, 10)}}
		}
		for _, n := range batch {
			fetched = append(fetched, n.String())
		}
		return out, nil
	}

	got, err := inBatches(names, 4, 1000, fetch)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		s := got[n]
		huge := strings.HasSuffix(n.String(), "/huge")
		if s == nil || (s.err != nil) != huge {
			t.Errorf("%s: %+v", n, s)
		}
	}

	fetched = nil
	got, err = inBatches(names, 1, 15, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if len(fetched) != 2 {
		t.Errorf("past its limit the listing fetched %v, not the first two refs alone", fetched)
	}
	if s := got[names[3]]; s == nil || !errors.Is(s.err, ErrTooLarge) {
		t.Errorf("a ref past the listing's limit did not read as too large: %+v", s)
	}
}

// A write is held to every bound a reader enforces, so what one pushes the
// next can fetch: past the tree entries a walk takes, it is refused.
func TestAWriteIsHeldToWhatAReaderWalks(t *testing.T) {
	files := map[string][]byte{}
	for n := range maxTreeEntries {
		files["state/demo/inst_01/"+strconv.Itoa(n)+".age"] = []byte{byte(n)}
	}
	if err := fitsAReader(files); err == nil {
		t.Fatal("a write past the tree entries a reader walks was let through")
	}
	small := map[string][]byte{"state/demo/inst_01/1.age": []byte("doc")}
	if err := fitsAReader(small); err != nil {
		t.Fatalf("a small write was refused: %v", err)
	}
}
