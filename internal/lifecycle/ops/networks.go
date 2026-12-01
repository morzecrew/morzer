package ops

import (
	"context"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// refuseForeignAttachments refuses, before any container is touched, a start
// of the services, or of the whole project with none named, that would
// re-create a network a container of another project is attached to. The
// daemon refuses to remove that network, by which time the runtime may have
// re-created another and disconnected its containers, and putting the old
// values back can then fail too (#474).
//
// A runtime that cannot tell leaves the start unchecked and says so: the start
// meets the same refusal from the daemon.
func (d *Deps) refuseForeignAttachments(
	ctx context.Context, st *engine.State, cfg ports.RuntimeConfig, services []string,
) error {
	inspector, ok := d.Runtime.(ports.NetworkInspector)
	if !ok {
		return nil
	}
	attached, err := inspector.NetworkAttachments(ctx, cfg, services)
	if err != nil {
		st.Detail("not checked what else is on the networks this start re-creates: %s",
			domain.AsError(err).Message)
		return nil
	}
	if len(attached) == 0 {
		return nil
	}
	return ports.RefuseNetworkAttachments(attached)
}
