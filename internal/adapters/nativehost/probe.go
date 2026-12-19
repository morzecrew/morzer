package nativehost

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// probeBound is how long Status waits on the checks it runs, together: the
// bound a status read's probes have (RFC 0073 §5.4).
const probeBound = 15 * time.Second

// Probe runs once, together, the checks of each running service in out, and
// reads its health from them: healthy when every one passes, unhealthy when
// one fails. A tcp or http check reads no working directory, so nothing is
// written. Any other may, and for a release program that is a copy Status must
// not write, so it is not run and its service stays unknown. So does a check
// the bound or the caller cut short, since its failure may be the bound's.
func Probe(ctx context.Context, health ports.HealthWaiter, services map[string]nativeplan.Service, out []ports.ServiceState) {
	if health == nil {
		return
	}
	// The worst a service's checks found: healthy, then unknown, then unhealthy.
	rank := map[ports.ServiceHealth]int{ports.HealthHealthy: 0, ports.HealthUnknown: 1, ports.HealthUnhealthy: 2}
	found := map[int]ports.ServiceHealth{}
	worse := func(i int, h ports.ServiceHealth) {
		if was, ok := found[i]; !ok || rank[h] > rank[was] {
			found[i] = h
		}
	}
	var specs []ports.CheckSpec
	var owner []int
	for i, st := range out {
		if st.State != ports.StateRunning {
			continue
		}
		for n, c := range services[st.Name].Health {
			if c.Type != domain.HealthTCP && c.Type != domain.HealthHTTP {
				worse(i, ports.HealthUnknown)
				continue
			}
			if c.Name == "" {
				c.Name = fmt.Sprintf("%s.health[%d]", st.Name, n)
			}
			specs, owner = append(specs, ports.CheckSpec{Check: c}), append(owner, i)
		}
	}
	// Each check alone, all at once, so whether the bound had passed when a
	// check failed is known for that check, not for the slowest beside it.
	probeCtx, cancel := context.WithTimeout(ctx, probeBound)
	defer cancel()
	got := make([]ports.ServiceHealth, len(specs))
	var wg sync.WaitGroup
	for k, spec := range specs {
		wg.Go(func() {
			res, err := health.CheckOnce(probeCtx, []ports.CheckSpec{spec})
			switch {
			case err == nil && len(res) == 1 && res[0].OK:
				got[k] = ports.HealthHealthy
			case err != nil || len(res) != 1 || probeCtx.Err() != nil:
				got[k] = ports.HealthUnknown
			default:
				got[k] = ports.HealthUnhealthy
			}
		})
	}
	wg.Wait()
	for k, h := range got {
		worse(owner[k], h)
	}
	for i, h := range found {
		out[i].Health = h
	}
}
