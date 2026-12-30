package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Typed keys and signature sets (RFC 0078 §5.1, rows 8 and 17).
//
// A key's text is `<suite>:<base64>`, and a bare base64 line is minisign, as
// every setting, roster and flag already holds one. Nothing here verifies a
// signature: these are the values the verifiers and the policy share, and the
// policy itself, JudgeSignatureSet, which decides from what a verifier
// reported. No signature algorithm package is imported here; the sizes are
// constants, pinned to crypto/mldsa's by the adapter's tests.

// SignatureSuite names a signature algorithm and parameter set, in RFC 0076
// row 14's words.
type SignatureSuite string

const (
	SuiteMinisign SignatureSuite = "minisign-ed25519"
	SuiteMLDSA65  SignatureSuite = "mldsa65"
	SuiteMLDSA87  SignatureSuite = "mldsa87"

	// SuiteSLHDSA has no verifier until RFC 0078's P5 (row 7). A signature
	// of it is reported unavailable rather than refused, so the release
	// that adds it does not make every older manager refuse the file; a
	// key of it is refused, since nothing could check against one.
	SuiteSLHDSA SignatureSuite = "slhdsa-sha2-256s"
)

// Exact sizes, in bytes, of what each suite's keys and signatures decode to.
const (
	MinisignPublicKeySize = 42
	MLDSA65PublicKeySize  = 1952
	MLDSA87PublicKeySize  = 2592
	MLDSA65SignatureSize  = 3309
	MLDSA87SignatureSize  = 4627
	SLHDSASignatureSize   = 29792
)

// PublicKey is a public key and the suite it is a key of.
type PublicKey struct {
	Suite SignatureSuite
	Bytes []byte // canonical public encoding; never a private key
}

// ParsePublicKey reads a key's text form. Surrounding whitespace is ignored;
// a suite it does not know, a value of the wrong length, and anything that is
// not one line are refused, and a key is never guessed at.
func ParsePublicKey(text string) (PublicKey, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return PublicKey{}, ValidationError(nil, "the key is empty")
	}
	if strings.ContainsAny(text, " \t\r\n") {
		return PublicKey{}, ValidationError(nil, "the key is not a single line").
			WithHint("a key is `<suite>:<base64>`, or the one base64 line minisign prints, " +
				"not the whole public-key file")
	}
	suite, encoded := SuiteMinisign, text
	if name, rest, typed := strings.Cut(text, ":"); typed {
		suite, encoded = SignatureSuite(name), rest
	}
	want, ok := publicKeySize[suite]
	if !ok {
		if suite == SuiteSLHDSA {
			return PublicKey{}, noVerifier(string(suite))
		}
		return PublicKey{}, ValidationError(nil, "%q is not a signature suite this manager knows", string(suite)).
			WithHint("a key is minisign's base64 line, or %s:<base64> or %s:<base64>",
				SuiteMLDSA65, SuiteMLDSA87)
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return PublicKey{}, ValidationError(nil, "the %s key is not base64", suite.label())
	}
	if len(raw) != want {
		return PublicKey{}, ValidationError(nil,
			"the key decodes to %d bytes and a %s public key is %d", len(raw), suite.label(), want)
	}
	if suite == SuiteMinisign && MinisignSLHDSA([2]byte(raw)) {
		return PublicKey{}, noVerifier("minisign's SLH-DSA")
	}
	return PublicKey{Suite: suite, Bytes: raw}, nil
}

func noVerifier(kind string) *Error {
	return ValidationError(nil, "%s keys have no verifier in this manager", kind).
		WithHint("trust an mldsa65 key, or minisign's Ed25519 key, which minisign 2 makes with `minisign -G -E`")
}

// MinisignSLHDSA reports whether a minisign key's algorithm bytes name SLH-DSA.
// minisign 2 makes such keys unless told `-E`. One has the length of an Ed25519
// key, and the minisign library checks
// and makes signatures by it with an SLH-DSA of its own, which is not the
// reviewed provider RFC 0078 decisions 3 and 7 ask for. Refused wherever a
// minisign key is read, so that none is taken for minisign-ed25519.
func MinisignSLHDSA(algorithm [2]byte) bool { return algorithm == [2]byte{'S', 'L'} }

var publicKeySize = map[SignatureSuite]int{
	SuiteMinisign: MinisignPublicKeySize,
	SuiteMLDSA65:  MLDSA65PublicKeySize,
	SuiteMLDSA87:  MLDSA87PublicKeySize,
}

// ID is a key's id, for display and for the key_id of a signature by it: the
// first 16 lowercase hex digits of SHA-256(suite || 0x00 || bytes). A minisign
// key's id is the one minisign prints, its eight id bytes read as a
// little-endian integer in uppercase hex.
func (k PublicKey) ID() string {
	if k.Suite == SuiteMinisign {
		if len(k.Bytes) != MinisignPublicKeySize {
			return ""
		}
		return fmt.Sprintf("%016X", binary.LittleEndian.Uint64(k.Bytes[2:10]))
	}
	return k.Fingerprint()[:16]
}

// Fingerprint is SHA-256(suite || 0x00 || bytes) in 64 lowercase hex digits,
// what an operator compares out of band: an ID, its first 16, names a key for
// display and is too short to stand against a key made to match it (RFC 0078
// decision 12; .telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/logs/rfc-0078.md, P2).
func (k PublicKey) Fingerprint() string {
	h := sha256.New()
	h.Write([]byte(k.Suite))
	h.Write([]byte{0})
	h.Write(k.Bytes)
	return hex.EncodeToString(h.Sum(nil))
}

// String is a key's canonical text: bare for minisign, so a manager from
// before typed keys reads every line it could read before.
func (k PublicKey) String() string {
	encoded := base64.StdEncoding.EncodeToString(k.Bytes)
	if k.Suite == SuiteMinisign {
		return encoded
	}
	return string(k.Suite) + ":" + encoded
}

// Equal reports whether two keys are the same key.
func (k PublicKey) Equal(o PublicKey) bool {
	return k.Suite == o.Suite && bytes.Equal(k.Bytes, o.Bytes)
}

// KeySuite is the suite a key's text names, whether or not the rest of it
// parses: a bare line is minisign's. Each verifier judges the keys of its own
// suites by it (RFC 0078 D3).
func KeySuite(text string) SignatureSuite {
	if name, _, typed := strings.Cut(strings.TrimSpace(text), ":"); typed {
		return SignatureSuite(name)
	}
	return SuiteMinisign
}

// HasMinisignKey reports whether keys hold one a minisign signature could be
// checked against: shape only, as the rest of Validate is.
func HasMinisignKey(keys []string) bool {
	for _, k := range keys {
		if strings.TrimSpace(k) != "" && KeySuite(k) == SuiteMinisign {
			return true
		}
	}
	return false
}

// ParseTrustedKeys parses the configured keys of every suite but minisign's,
// which the minisign verifier judges, reporting a bad one by position. A key
// of a suite this manager cannot check is a configuration error, as a
// malformed minisign key is: skipped, it would be a key the operator trusts
// that checks nothing.
func ParseTrustedKeys(raw []string) ([]PublicKey, error) {
	var out []PublicKey
	for i, s := range raw {
		if strings.TrimSpace(s) == "" || KeySuite(s) == SuiteMinisign {
			continue
		}
		key, err := ParsePublicKey(s)
		if err != nil {
			return nil, ValidationError(err,
				"policy.signing_keys[%d] is not a key this manager can check: %s", i, AsError(err).Message).
				WithHint("remove it with `morzer release trust remove`, and trust a minisign, mldsa65 or mldsa87 key")
		}
		out = append(out, key)
	}
	return out, nil
}

// SignatureEntry is one signature in a signature file.
type SignatureEntry struct {
	Suite SignatureSuite
	KeyID string
	Bytes []byte
}

// SignaturePurpose is what a signature is for. Its context string is the
// ML-DSA context, so a signature made for one purpose fails as another.
type SignaturePurpose string

const (
	PurposeRelease      SignaturePurpose = "release"
	PurposeManager      SignaturePurpose = "manager"
	PurposeChannelIndex SignaturePurpose = "channel-index"
	PurposeAttestation  SignaturePurpose = "attestation"
	PurposeFleet        SignaturePurpose = "fleet"
	PurposeFacts        SignaturePurpose = "facts"
	PurposeSupport      SignaturePurpose = "support"
	PurposeDesiredState SignaturePurpose = "desired-state"
)

// Context is the ML-DSA context string for the purpose.
func (p SignaturePurpose) Context() string { return "morzer-" + string(p) }

// suite is the post-quantum suite the purpose's keys are (row 6): ML-DSA-87
// for the manager's root, ML-DSA-65 for everything else.
func (p SignaturePurpose) suite() SignatureSuite {
	if p == PurposeManager {
		return SuiteMLDSA87
	}
	return SuiteMLDSA65
}

// SignatureFileFormat is the one format ParseSignatureFile reads.
const SignatureFileFormat = "morzer.signatures/v1"

// The signature file's bounds (§5.2). 64 KiB holds an ML-DSA-87 and an
// SLH-DSA-SHA2-256s signature in base64 together.
const (
	MaxSignatureFileSize = 64 << 10
	MaxSignatureEntries  = 4
)

var signatureSize = map[SignatureSuite]int{
	SuiteMLDSA65: MLDSA65SignatureSize,
	SuiteMLDSA87: MLDSA87SignatureSize,
	SuiteSLHDSA:  SLHDSASignatureSize,
}

var keyIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

type signatureFile struct {
	Format     string               `json:"format"`
	Purpose    string               `json:"purpose"`
	Signatures []signatureFileEntry `json:"signatures"`
}

type signatureFileEntry struct {
	Suite     string `json:"suite"`
	KeyID     string `json:"key_id"`
	Signature string `json:"signature"`
}

// ParseSignatureFile reads the signature file called name, signed for purpose.
// It is decoded strictly: past MaxSignatureFileSize, more than
// MaxSignatureEntries entries or none, an unknown field, another format or
// purpose, a suite this manager does not know, a signature not of its suite's
// exact length, and a key id given twice are each refused.
func ParseSignatureFile(name string, raw []byte, purpose SignaturePurpose) ([]SignatureEntry, error) {
	if len(raw) > MaxSignatureFileSize {
		return nil, malformedSigs(name, "it is larger than %d bytes", MaxSignatureFileSize)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var file signatureFile
	if err := dec.Decode(&file); err != nil {
		return nil, malformedSigs(name, "%s", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, malformedSigs(name, "something follows its JSON object after it ends")
	}
	switch {
	case file.Format != SignatureFileFormat:
		return nil, malformedSigs(name, "its format is %q, not %q", file.Format, SignatureFileFormat)
	case file.Purpose != string(purpose):
		return nil, malformedSigs(name, "its purpose is %q, not %q", file.Purpose, purpose)
	case len(file.Signatures) == 0:
		return nil, malformedSigs(name, "it holds no signatures")
	case len(file.Signatures) > MaxSignatureEntries:
		return nil, malformedSigs(name, "it holds %d signatures, and at most %d are read",
			len(file.Signatures), MaxSignatureEntries)
	}
	out := make([]SignatureEntry, 0, len(file.Signatures))
	seen := make(map[string]bool, len(file.Signatures))
	for i, e := range file.Signatures {
		suite := SignatureSuite(e.Suite)
		want, known := signatureSize[suite]
		switch {
		case suite == SuiteMinisign:
			return nil, malformedSigs(name, "signature %d is %s, whose signatures travel in .minisig files", i, suite)
		case !known:
			return nil, malformedSigs(name, "signature %d is of suite %q, which this manager does not know", i, e.Suite)
		case !keyIDPattern.MatchString(e.KeyID):
			return nil, malformedSigs(name, "signature %d's key_id %q is not 16 lowercase hex digits", i, e.KeyID)
		case seen[e.KeyID]:
			return nil, malformedSigs(name, "key_id %s signs more than once", e.KeyID)
		}
		sig, err := base64.StdEncoding.DecodeString(e.Signature)
		if err != nil {
			return nil, malformedSigs(name, "signature %d is not base64", i)
		}
		if len(sig) != want {
			return nil, malformedSigs(name, "signature %d decodes to %d bytes and a %s signature is %d",
				i, len(sig), suite, want)
		}
		seen[e.KeyID] = true
		out = append(out, SignatureEntry{Suite: suite, KeyID: e.KeyID, Bytes: sig})
	}
	return out, nil
}

// FormatSignatureFile writes entries, signed for purpose, as the signature file
// called name. What ParseSignatureFile would refuse, past the bounds included,
// is refused rather than written: the file is read back before it is returned,
// so the writer cannot drift from the reader (RFC 0078 decision 29).
func FormatSignatureFile(name string, purpose SignaturePurpose, entries []SignatureEntry) ([]byte, error) {
	file := signatureFile{
		Format:     SignatureFileFormat,
		Purpose:    string(purpose),
		Signatures: make([]signatureFileEntry, 0, len(entries)),
	}
	for _, e := range entries {
		file.Signatures = append(file.Signatures, signatureFileEntry{
			Suite: string(e.Suite), KeyID: e.KeyID, Signature: base64.StdEncoding.EncodeToString(e.Bytes),
		})
	}
	raw, err := json.Marshal(file) // compact: signed files are not re-encoded (#726)
	if err != nil {
		return nil, ValidationError(err, "cannot write %s", name)
	}
	raw = append(raw, '\n')
	if _, err := ParseSignatureFile(name, raw, purpose); err != nil {
		return nil, ValidationError(err, "cannot write %s", name)
	}
	return raw, nil
}

func malformedSigs(name, format string, args ...any) *Error {
	return ValidationError(nil, "%s is not a signature file this manager reads: %s",
		name, fmt.Sprintf(format, args...)).
		WithHint("a signature file is morzer's %s JSON; do not use what it signs until it is replaced",
			SignatureFileFormat)
}

// KeyResult is whether a signature by one trusted key verified.
type KeyResult struct {
	Key      PublicKey
	Verified bool
}

// Coverage is what was found for one suite.
type Coverage string

const (
	// CoverageVerified: a signature verified against a trusted key.
	CoverageVerified Coverage = "verified"
	// CoverageUnverified: signatures are present, and no key of the suite
	// is trusted to check them against.
	CoverageUnverified Coverage = "unverified"
	// CoverageAbsent: no signature of the suite.
	CoverageAbsent Coverage = "absent"
	// CoverageUnavailable: a suite this manager has no verifier for.
	CoverageUnavailable Coverage = "unavailable"
)

// SuiteCoverage is what was found for one suite of one artifact.
type SuiteCoverage struct {
	Suite  SignatureSuite `json:"suite"`
	Result Coverage       `json:"result"`
	KeyID  string         `json:"key_id,omitempty"`
}

// JudgeSignatureSet decides what the signature file called name means in P1
// (RFC 0078 D2). entries is nil when the file is absent, which changes
// nothing. For each suite, an entry that verified against a trusted key is
// verified; with no trusted key of the suite, present signatures are
// unverified; with a trusted key and signatures of the suite none of which
// verified against one, the artifact is refused, as a minisign signature that
// verifies against no trusted key is; and when required, set only by a vendor
// naming a key of the suite with --signing-key (D11), a suite with a trusted
// key and no signature that verified is refused too.
func JudgeSignatureSet(
	name string, purpose SignaturePurpose, entries []SignatureEntry,
	trusted []PublicKey, results []KeyResult, required bool,
) ([]SuiteCoverage, error) {
	suites := []SignatureSuite{purpose.suite()}
	add := func(s SignatureSuite) {
		if slices.Contains(suites, s) {
			return
		}
		suites = append(suites, s)
	}
	for _, k := range trusted {
		add(k.Suite)
	}
	for _, e := range entries {
		add(e.Suite)
	}

	out := make([]SuiteCoverage, 0, len(suites))
	for _, s := range suites {
		var keys, signatures int
		for _, k := range trusted {
			if k.Suite == s {
				keys++
			}
		}
		for _, e := range entries {
			if e.Suite == s {
				signatures++
			}
		}
		verifiedBy := ""
		for _, r := range results {
			if r.Verified && r.Key.Suite == s {
				verifiedBy = r.Key.ID()
				break
			}
		}
		switch {
		case verifiedBy != "":
			out = append(out, SuiteCoverage{Suite: s, Result: CoverageVerified, KeyID: verifiedBy})
		case s == SuiteSLHDSA:
			out = append(out, SuiteCoverage{Suite: s, Result: CoverageUnavailable})
		case keys == 0 && signatures > 0:
			out = append(out, SuiteCoverage{Suite: s, Result: CoverageUnverified})
		case signatures > 0:
			return nil, ValidationError(ErrValidation,
				"%s's %s signature does not verify against any trusted %s key", name, s, s).
				WithHint("it was not signed by a %s key this installation trusts. "+
					"Do not use it; check where it came from, and check "+
					"policy.signing_keys names the vendor's current key.", s)
		case keys > 0 && required && entries == nil:
			return nil, ValidationError(nil,
				"--signing-key names a %s key, but there is no %s", s, name).
				WithHint("sign it with that key, or leave the %s key out of --signing-key", s)
		case keys > 0 && required:
			return nil, ValidationError(nil,
				"--signing-key names a %s key, but %s carries no %s signature", s, name, s).
				WithHint("sign it with that key, or leave the %s key out of --signing-key", s)
		default:
			out = append(out, SuiteCoverage{Suite: s, Result: CoverageAbsent})
		}
	}
	return out, nil
}

// label is how a message names the suite: minisign's by its tool's name.
func (s SignatureSuite) label() string {
	if s == SuiteMinisign {
		return "minisign"
	}
	return string(s)
}

// SiblingCoverage is the coverage of an artifact whose post-quantum set no key
// can verify yet (RFC 0078 D5): minisign as its reader found it, and the
// purpose's suite unverified when a set sits beside the artifact and absent
// when none does. The set is not read: nothing could check it.
func SiblingCoverage(purpose SignaturePurpose, minisign Coverage, setPresent bool) []SuiteCoverage {
	set := CoverageAbsent
	if setPresent {
		set = CoverageUnverified
	}
	return []SuiteCoverage{{Suite: SuiteMinisign, Result: minisign}, {Suite: purpose.suite(), Result: set}}
}

// Coverage is a minisign signature's outcome as coverage: verified by a key
// this installation signs or signed with, absent when there is none, and
// otherwise present and verified by no key it knows.
func (r SignatureResult) Coverage() Coverage {
	switch r.Outcome {
	case SignedByCurrentKey, SignedByPredecessor:
		return CoverageVerified
	case Unsigned:
		return CoverageAbsent
	}
	return CoverageUnverified
}

// CoverageLine renders coverage for a terminal: "minisign ✓, mldsa65 ✓", or
// "mldsa65 absent".
func CoverageLine(coverage []SuiteCoverage) string {
	parts := make([]string, 0, len(coverage))
	for _, c := range coverage {
		name := c.Suite.label()
		result := string(c.Result)
		if c.Result == CoverageVerified {
			result = "✓"
		}
		parts = append(parts, name+" "+result)
	}
	return strings.Join(parts, ", ")
}
