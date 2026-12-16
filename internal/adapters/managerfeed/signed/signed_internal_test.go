package signed

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The root RootKey gives is the caller's own: changing it changes nothing an
// unpacker verifies against.
func TestTheRootKeyGivenIsACopy(t *testing.T) {
	key := RootKey()
	key.Bytes[0] ^= 0xff
	assert.NotEqual(t, root.Fingerprint(), key.Fingerprint())
	assert.Equal(t, root.Fingerprint(), RootKey().Fingerprint(), "changing the key given changed the root")
}
