package launchd

import (
	"context"
	"errors"
	"os/user"
	"strconv"

	"github.com/morzecrew/morzer/internal/domain"
)

// lookupIDs is the uid of the user name, and the gid of group, or of the
// user's primary group when group is empty, as the host's directory services
// answer: on a Mac, os/user asks libSystem, which reads them, with no cgo.
func lookupIDs(_ context.Context, name, group string) (uid, gid int, err error) {
	u, err := user.Lookup(name)
	if errors.As(err, new(user.UnknownUserError)) {
		return -1, -1, domain.ValidationError(err, "the service user %q does not exist on this host", name).
			WithHint("launchd runs each service as the user its file names")
	}
	if err != nil {
		return -1, -1, domain.RuntimeError(err, "cannot look up the service user %q", name)
	}
	gidText := u.Gid
	if group != "" {
		g, err := user.LookupGroup(group)
		if errors.As(err, new(user.UnknownGroupError)) {
			return -1, -1, domain.ValidationError(err, "the service group %q does not exist on this host", group)
		}
		if err != nil {
			return -1, -1, domain.RuntimeError(err, "cannot look up the service group %q", group)
		}
		gidText = g.Gid
	}
	uid, uerr := strconv.Atoi(u.Uid)
	gid, gerr := strconv.Atoi(gidText)
	if uerr != nil || gerr != nil {
		return -1, -1, domain.Internal(nil, "the host gave %q the ids %s:%s, which are not numbers", name, u.Uid, gidText)
	}
	return uid, gid, nil
}
