package launchd

import (
	"os"
	"os/user"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

func TestLookupIDsAsksTheHost(t *testing.T) {
	me, err := user.Current()
	require.NoError(t, err)
	uid, gid, err := lookupIDs(ctx, me.Username, "")
	require.NoError(t, err)
	assert.Equal(t, os.Getuid(), uid)
	assert.Equal(t, me.Gid, strconv.Itoa(gid), "an empty group is the user's primary")

	group, err := user.LookupGroupId(me.Gid)
	require.NoError(t, err)
	_, gid, err = lookupIDs(ctx, me.Username, group.Name)
	require.NoError(t, err)
	assert.Equal(t, me.Gid, strconv.Itoa(gid))

	_, _, err = lookupIDs(ctx, "morzer-no-such-user", "")
	require.ErrorIs(t, err, domain.ErrValidation)
	_, _, err = lookupIDs(ctx, me.Username, "morzer-no-such-group")
	require.ErrorIs(t, err, domain.ErrValidation)
}
