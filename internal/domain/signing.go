package domain

import "strings"

// Signing succession across a rebuild.
//
// An export carries the installation identity and the *encrypted* secret state,
// and deliberately not the machine's private keys -- neither the age identity
// (RFC 0003) nor the signing key (RFC 0028 decision 4). An export travels to a
// bucket, and a signing key inside one signs as the machine for whoever finds
// it.
//
// So a rebuilt machine is honestly a **different signer**, and the design makes
// that visible rather than silent: the predecessor's public key is recorded, so
// a verifier following a chain across a rebuild can say "signed by a predecessor
// of this installation" instead of "unknown signer".
//
// What this is not: proof that the rebuild was legitimate. Anyone holding the
// export can import it and record the same predecessor. It is provenance for an
// operator reading their own history, and every consumer carries that bound in
// its own artifact rather than relying on this comment (RFC 0025 decision 2).

// SucceedSigning returns the installation as a *new signer* that remembers the
// old one.
//
// The current public key becomes the newest entry in PreviousKeys, and
// PublicKey is cleared: the importing machine has not minted its key yet, and
// leaving the predecessor's there would produce a machine claiming to sign with
// a key it does not hold. That is the disagreement RFC 0028 §5.4 refuses, so
// writing it here would be manufacturing the exact state the refusal exists to
// catch.
//
// Idempotent in the way that matters: an export from a machine that never
// signed has no key to carry, and this records nothing rather than an empty
// predecessor entry that a verifier would have to skip.
//
// The ML-DSA key retires with the minisign key, the minisign one first, each
// keeping its suite (RFC 0078 decision 18).
func (i Installation) SucceedSigning(at Time, reason RetirementReason) Installation {
	previous := make([]RetiredKey, 0, len(i.Signing.PreviousKeys)+2)
	for _, key := range []string{i.Signing.PublicKey, i.Signing.PQKey} {
		if strings.TrimSpace(key) != "" {
			previous = append(previous, RetiredKey{Key: key, RetiredAt: at, Reason: reason})
		}
	}
	if len(previous) == 0 {
		// Nothing to succeed. Note that PreviousKeys is still carried
		// through untouched by the copy below -- a machine rebuilt
		// twice, whose middle incarnation never signed, keeps the
		// chain from before it.
		i.Signing.PreviousKeys = copyRetiredKeys(i.Signing.PreviousKeys)
		return i
	}
	previous = append(previous, i.Signing.PreviousKeys...)

	i.Signing = Signing{PreviousKeys: previous}
	return i
}

// RetireReplaced returns s with each key of prev that s no longer holds as
// its suite's current key retired as RetiredByRepair, minisign's first, ahead
// of the predecessors s already records. A key s holds as well, or a suite
// prev had no key for, retires nothing.
func (s Signing) RetireReplaced(prev Signing, at Time) Signing {
	var replaced []RetiredKey
	for _, pair := range [][2]string{{prev.PublicKey, s.PublicKey}, {prev.PQKey, s.PQKey}} {
		if strings.TrimSpace(pair[0]) != "" && pair[0] != pair[1] {
			replaced = append(replaced, RetiredKey{Key: pair[0], RetiredAt: at, Reason: RetiredByRepair})
		}
	}
	s.PreviousKeys = append(replaced, copyRetiredKeys(s.PreviousKeys)...)
	return s
}

// copyRetiredKeys detaches the slice so a caller mutating the returned
// installation cannot reach into the one it was built from.
//
// The whole point of these functions being value-to-value is that the input is
// unchanged, and a shared backing array is that promise being false in the one
// case nobody tests.
func copyRetiredKeys(in []RetiredKey) []RetiredKey {
	if in == nil {
		return nil
	}
	return append([]RetiredKey(nil), in...)
}

// minisignRetiredKeys is the predecessors a v4 statement names: minisign's
// alone, since v4's `previous_keys[].key` is a minisign line and the typed
// keys are v5's (RFC 0078 decision 49). A fresh slice, as copyRetiredKeys
// gives.
func minisignRetiredKeys(in []RetiredKey) []RetiredKey {
	var out []RetiredKey
	for _, key := range in {
		if KeySuite(key.Key) == SuiteMinisign {
			out = append(out, key)
		}
	}
	return out
}
