package ops

import (
	"encoding/json"
	"os"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// releaseDigest is what manager/release-digest.json keeps: the digest of the
// release at Root, taken when a stat of its files gave Fingerprint (#724).
type releaseDigest struct {
	Root        string `json:"root"`
	Fingerprint string `json:"fingerprint"`
	Digest      string `json:"digest"`
}

// cachedDigestTree is atomicfs.DigestTree for a release whose files a stat
// says are unchanged since it was last hashed: it returns that digest, and
// hashes the release and records it again otherwise. The fingerprint is taken
// before the hash, so a file changed during it is hashed again next time. The
// record is derived: one that cannot be read or written costs a full hash.
func (d *Deps) cachedDigestTree(root string) (string, error) {
	fingerprint, err := atomicfs.TreeFingerprint(root)
	if err != nil {
		return "", err
	}
	path := d.Paths.ReleaseDigestFile()
	var kept releaseDigest
	if raw, readErr := os.ReadFile(path); readErr == nil && json.Unmarshal(raw, &kept) == nil &&
		kept.Root == root && kept.Fingerprint == fingerprint && kept.Digest != "" {
		return kept.Digest, nil
	}
	digest, err := atomicfs.DigestTree(root)
	if err != nil {
		return "", err
	}
	if body, marshalErr := json.Marshal(releaseDigest{Root: root, Fingerprint: fingerprint, Digest: digest}); marshalErr == nil {
		_ = atomicfs.WriteFile(path, append(body, '\n'), 0o640)
	}
	return digest, nil
}
