package cli

import (
	"context"
	"maps"
	"slices"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
)

// payloadNeeds is, for each `images` key a native service runs, the platforms
// its runtime runs it on.
type payloadNeeds map[string][]domain.Platform

// checkNativePayloads asks each image a native service runs for its payload on
// every platform the runtime runs it on, for every architecture a manager is
// built for there that the release declares (RFC 0074 decision 23): of the
// bundle's own layout for a bundled image, and of its registry otherwise. Only
// the index is read, as Pull would read it. A release whose runtimes run no
// native program asks nothing of anything.
func checkNativePayloads(ctx context.Context, rel domain.Release, needs payloadNeeds) error {
	for _, name := range slices.Sorted(maps.Keys(needs)) {
		// Declared: checkRuntimeFiles refused an image the manifest lacks.
		spec := rel.Manifest.Images[name]
		src, err := nativepayload.Source(ctx, spec, rel.Root)
		if err != nil {
			return err
		}
		for _, p := range needs[name] {
			for _, arch := range buildsOn(p, rel.Manifest.Requirements.Architectures) {
				if err := nativepayload.HasPayload(ctx, src, name, spec.Ref, string(p), arch); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
