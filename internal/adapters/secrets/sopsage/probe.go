package sopsage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// The probe's two values: nothing secret, and fixed, so a stub sops in a test
// can answer with them.
var probeValues = map[string]string{"first": "probe-value-one", "second": "probe-value-two"}

// ProbeHybrid round-trips a document through this host's sops and a throwaway
// hybrid identity, satisfying ports.SOPSProber (RFC 0077 §5.3).
//
// Everything happens in a private temporary directory that is removed after:
// the identity is generated for the probe and never kept, and the store's own
// file, identity and lock are not touched. The steps are the ones hybrid state
// needs: an encrypt to the hybrid key whose header names that key alone, then
// a decrypt and re-encrypt, then a decrypt that gives back both values.
//
// It does not encrypt to a mixed list: every write refuses one whatever sops
// does, and what sops does is pinned by the contract suite (log, E9).
func (s *Store) ProbeHybrid(ctx context.Context) ports.SOPSProbe {
	dir, err := os.MkdirTemp("", "morzer-sops-probe-")
	if err != nil {
		return failedProbe("cannot make a directory to probe in: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	identity, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	if err != nil {
		return failedProbe("cannot generate a hybrid identity to probe with: %v", err)
	}
	identityFile := filepath.Join(dir, "identity")
	if err := atomicfs.WriteFile(identityFile, []byte(identity+"\n"), 0o400); err != nil {
		return failedProbe("cannot write the probe's identity: %v", err)
	}

	probe := *s
	probe.file = filepath.Join(dir, "probe.sops.yaml")
	probe.identityFile = identityFile
	probe.locker = nil

	if err := probe.Set(ctx, "first", domain.NewSecret(probeValues["first"])); err != nil {
		return failedProbe("sops did not encrypt to a hybrid age key: %s", domain.AsError(err).Message)
	}
	keys, err := probe.StateRecipients(readOrNothing(probe.file))
	if err != nil || len(keys) != 1 || keys[0] != public {
		return failedProbe("the header sops wrote does not name the hybrid key alone (%d keys)", len(keys))
	}
	if err := probe.Set(ctx, "second", domain.NewSecret(probeValues["second"])); err != nil {
		return failedProbe("sops did not decrypt through a hybrid identity: %s", domain.AsError(err).Message)
	}
	set, err := probe.Load(ctx)
	if err != nil {
		return failedProbe("sops did not decrypt through a hybrid identity: %s", domain.AsError(err).Message)
	}
	for name, want := range probeValues {
		if got, ok := set.Get(name); !ok || got.Reveal() != want {
			return failedProbe("what sops decrypted is not what was encrypted")
		}
	}
	return ports.SOPSProbe{Verified: true}
}

func failedProbe(format string, args ...any) ports.SOPSProbe {
	return ports.SOPSProbe{Problem: fmt.Sprintf(format, args...)}
}

// readOrNothing is the probe's own file, or nothing: an absent file names no keys,
// which the header check reports.
func readOrNothing(path string) []byte {
	data, _ := os.ReadFile(path)
	return data
}
