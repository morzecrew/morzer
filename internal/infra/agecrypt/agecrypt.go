// Package agecrypt encrypts and decrypts a stream to a set of age recipients.
//
// It exists so a backup artifact can be protected by the same keys that
// protect the secret state. That is the whole design: the recipient set is not
// a second thing to manage, it is the one `init` already insists on -- this
// machine's identity plus at least one offline recovery key -- so a backup
// that leaves the machine is readable by exactly the people who could already
// read the deployment's secrets, and by nobody else.
//
// Not a port. There is no second implementation to swap in: age is the
// project's encryption, chosen once in RFC 0003, and an interface here would
// be an abstraction over a single case. It sits in infra beside atomicfs for
// the same reason.
//
// Streaming throughout. A database dump is not something to hold in memory,
// and age's format is chunked AEAD, so encrypting a hundred gigabytes costs a
// buffer rather than a hundred gigabytes.
package agecrypt

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"filippo.io/age"
	"filippo.io/age/armor"

	"github.com/morzecrew/morzer/internal/domain"
)

// Extension marks an encrypted artifact inside a backup.
const Extension = ".age"

// ErrIdentityUnreadable is a Decrypt that failed before it saw the ciphertext:
// the identity is missing, unreadable or not an identity. A caller that keeps
// a record of what would not decrypt tells this apart, since it is a fault of
// the machine and not of what it was given.
var ErrIdentityUnreadable = errors.New("the age identity cannot be read")

// Encrypt writes the contents of src to dst, encrypted to every recipient.
//
// The recipients are one suite, as every set is (ValidateSet). A key listed
// twice is dropped rather than refused: a backup's set is read from the secret
// state's header, and the release before this one encrypted to a repeated key
// without complaint.
//
// An empty recipient list is refused rather than treated as "no encryption".
// Silently writing plaintext when the caller asked for encryption is the
// failure this package exists to prevent, and it would be invisible until the
// day somebody read the file.
func Encrypt(dst io.Writer, src io.Reader, recipients []string) error {
	if len(recipients) == 0 {
		return domain.SecretsError(nil, "refusing to encrypt to an empty recipient set").
			WithHint("nothing would be able to read the result")
	}

	parsed, _, err := parseSet(Unique(recipients))
	if err != nil {
		return err
	}

	w, err := age.Encrypt(dst, parsed...)
	if err != nil {
		return domain.SecretsError(err, "cannot start encrypting")
	}
	if _, err := io.Copy(w, src); err != nil {
		// Closed on the error path too: the writer holds a buffer, and
		// leaving it open would leak it for the life of the process.
		_ = w.Close()
		return domain.SecretsError(err, "cannot encrypt")
	}
	// The close is what writes the final chunk and its authentication tag,
	// so a discarded error here is a truncated file that decrypts to
	// nothing.
	if err := w.Close(); err != nil {
		return domain.SecretsError(err, "cannot finish encrypting")
	}
	return nil
}

// EncryptArmored encrypts plaintext to one recipient as ASCII-armored age, the
// form an operator can copy out of a terminal and decrypt with `age -d` (RFC
// 0077 §5.5, step 3).
func EncryptArmored(plaintext []byte, recipient string) (string, error) {
	var out bytes.Buffer
	a := armor.NewWriter(&out)
	if err := Encrypt(a, bytes.NewReader(plaintext), []string{recipient}); err != nil {
		return "", err
	}
	if err := a.Close(); err != nil {
		return "", domain.SecretsError(err, "cannot finish encrypting")
	}
	return out.String(), nil
}

// Decrypt writes the contents of src to dst, using the identities in the file
// at identityPath.
//
// A failure here is not only "wrong key". age's format is authenticated, so a
// ciphertext that has been altered by a byte fails to decrypt rather than
// producing altered plaintext -- which is a stronger guarantee than the
// checksum in the backup manifest, and the reason the manifest checksums the
// stored bytes rather than the plaintext.
func Decrypt(dst io.Writer, src io.Reader, identityPath string) error {
	r, err := open(src, identityPath)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, r); err != nil {
		return domain.SecretsError(err, "cannot decrypt")
	}
	return nil
}

// CheckIdentity refuses what Decrypt would refuse before it decrypts a byte:
// an identity file it cannot read, or one with no identity src is encrypted
// to. It reads src's header and no further than the nonce after it, so a
// caller can ask it of a large file before it commits to decrypting one.
func CheckIdentity(src io.Reader, identityPath string) error {
	_, err := open(src, identityPath)
	return err
}

// open reads the identities at identityPath and src's header, and returns the
// reader of its content, which has decrypted nothing yet.
func open(src io.Reader, identityPath string) (io.Reader, error) {
	if identityPath == "" {
		return nil, domain.SecretsError(ErrIdentityUnreadable, "no age identity was given to decrypt with")
	}

	f, err := os.Open(identityPath)
	if err != nil {
		return nil, domain.SecretsError(fmt.Errorf("%w: %w", ErrIdentityUnreadable, err),
			"cannot read the age identity at %s", identityPath).
			WithHint("restore it from your backup, or pass --identity <key> to use " +
				"the offline recovery key instead")
	}
	defer func() { _ = f.Close() }()

	identities, err := age.ParseIdentities(f)
	if err != nil {
		// Never wrap the parse error: age quotes the offending line back
		// ("unknown identity type: %q"), and the offending line of an
		// identity file is a private key. The path is what the operator
		// needs; the bytes are what a log must never hold.
		return nil, domain.SecretsError(ErrIdentityUnreadable, "the age identity at %s is not valid", identityPath).
			WithHint("the file should contain a line starting with AGE-SECRET-KEY-")
	}

	r, err := age.Decrypt(src, identities...)
	if err != nil {
		return nil, domain.SecretsError(err, "cannot decrypt: no identity in %s matches", identityPath).
			WithHint("this backup was encrypted for a different set of keys; " +
				"try the offline recovery key with --identity")
	}
	return r, nil
}

// ValidateRecipient reports whether a string is a key this package could
// encrypt to, without encrypting anything.
//
// It exists for the caller that has to refuse *before* it has bytes to write.
// A support bundle declaring recipients collects an archive's worth of an
// installation first; discovering the typo at the encrypt call would mean
// either a refusal after the work or, far worse, a plaintext fallback.
//
// Deliberately the same parse `Encrypt` performs, not a second one that agrees
// with it today. A validator that accepts what the encryptor rejects turns a
// clean refusal into a failure half way through an operation, and one that
// rejects what the encryptor accepts invents a failure of its own.
func ValidateRecipient(key string) error {
	_, _, err := ParseRecipient(key)
	return err
}

func parseRecipient(key string) (age.Recipient, error) {
	if isIdentity(key) {
		return nil, privateKeyError()
	}
	r, err := age.ParseX25519Recipient(strings.TrimSpace(key))
	if err != nil {
		return nil, domain.SecretsError(err, "%q is not a valid age recipient", short(key)).
			WithHint("an age public key starts with `age1`, and a hybrid post-quantum one with `age1pq1`; " +
				"copy it whole, on one line")
	}
	return r, nil
}

// isIdentity reports whether key holds an age private key, or a plugin's
// identity, pasted where a recipient belongs. Refused before age parses it:
// age's error quotes the whole input, and even a shortened quote keeps the
// last six characters, a checksum computed from the key.
//
// Anywhere in the input, not only at its start: the key file pasted whole
// opens with age-keygen's comment, and a key copied out of JSON or YAML keeps
// its quotes (RFC 0077 log, E16). A recipient never holds either prefix, since
// bech32 has no hyphen.
func isIdentity(key string) bool {
	upper := strings.ToUpper(key)
	return strings.Contains(upper, "AGE-SECRET-KEY-") || strings.Contains(upper, "AGE-PLUGIN-")
}

func privateKeyError() error {
	return domain.SecretsError(nil, "that is an age private key, not a recipient").
		WithHint("give its public half, which starts with `age1`: `age-keygen -y <file>` prints it")
}

// short abbreviates a key for a message that already says enough.
func short(k string) string {
	k = strings.TrimSpace(k)
	if len(k) <= 20 {
		return k
	}
	return k[:12] + "…" + k[len(k)-6:]
}

// Suite is the kind of key a recipient is, named as RFC 0076 decision 14 names
// it. It is whichever of age's parsers accepted the key, never a prefix test
// of this repository's: a key that only looks like a suite's is not one.
type Suite string

const (
	// SuiteX25519 is age's classical recipient, `age1…`, 62 characters.
	SuiteX25519 Suite = "age-x25519"
	// SuiteHybrid is age's ML-KEM-768 + X25519 recipient, `age1pq1…`,
	// 1,959 characters.
	SuiteHybrid Suite = "age-mlkem768x25519"
)

// ErrMixedSuites is a set of recipients holding keys of more than one suite.
//
// sops encrypts to such a set without complaint, and the file it writes then
// opens through the classical key alone: the hybrid keys beside it protect
// nothing. So every write of a set refuses one (RFC 0077 decision 1), and a
// caller tells this refusal apart from a malformed key with errors.Is.
var ErrMixedSuites = errors.New("the age recipients are of more than one suite")

// ParseRecipient parses a recipient of either suite and says which it is.
func ParseRecipient(key string) (age.Recipient, Suite, error) {
	// The hybrid parser first, and its refusal discarded: when neither
	// accepts the key, the X25519 parser's refusal is the one reported, as
	// it was when there was one suite.
	if r, err := age.ParseHybridRecipient(strings.TrimSpace(key)); err == nil {
		return r, SuiteHybrid, nil
	}
	r, err := parseRecipient(key)
	if err != nil {
		return nil, "", err
	}
	return r, SuiteX25519, nil
}

// ValidateSet reports the suite of a set of recipients, refusing a set that is
// empty, names a key twice, holds a key that is not one, or mixes suites.
//
// Every write of a set calls it before it does any work, so the refusal comes
// before a decrypt, a lock or a byte of output, and names the mixture.
func ValidateSet(keys []string) (Suite, error) {
	_, suite, err := parseSet(keys)
	return suite, err
}

func parseSet(keys []string) ([]age.Recipient, Suite, error) {
	if len(keys) == 0 {
		return nil, "", domain.SecretsError(nil, "the set of age recipients is empty").
			WithHint("nothing would be able to read the result")
	}
	parsed := make([]age.Recipient, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	var suite Suite
	var first string
	for _, key := range keys {
		r, s, err := ParseRecipient(key)
		if err != nil {
			return nil, "", err
		}
		key = strings.TrimSpace(key)
		if seen[key] {
			return nil, "", domain.SecretsError(nil, "%s is listed twice among the age recipients", short(key))
		}
		seen[key] = true
		switch {
		case suite == "":
			suite, first = s, key
		case s != suite:
			return nil, "", domain.SecretsError(ErrMixedSuites, "%s is %s but %s is %s",
				short(first), suite, short(key), s).
				WithHint("remove the other suite's keys; one set of recipients holds keys of one suite")
		}
		parsed = append(parsed, r)
	}
	return parsed, suite, nil
}

// Unique drops repeated keys, keeping the first of each in order.
//
// ValidateSet refuses a repeat, as RFC 0077 §5.1 specifies, and the release
// before it took one wherever a set was read from a file: a caller whose set
// may hold one today passes it through here first, so nothing that worked
// starts failing on a repeat (RFC 0077 log, E7).
func Unique(keys []string) []string {
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	return out
}

// PublicKeyFromIdentity derives the recipient of the first key in the contents
// of an identity file, and its suite.
//
// Its error never carries age's: what age could quote from an identity file is
// a private key. The caller knows which file it read and names that.
func PublicKeyFromIdentity(data []byte) (string, Suite, error) {
	identities, err := age.ParseIdentities(bytes.NewReader(data))
	if err != nil {
		return "", "", domain.SecretsError(ErrIdentityUnreadable, "not a valid age identity").
			WithHint("the file should contain a line starting with AGE-SECRET-KEY-")
	}
	// ParseIdentities refuses a file with no keys, so there is a first.
	switch id := identities[0].(type) {
	case *age.X25519Identity:
		return id.Recipient().String(), SuiteX25519, nil
	case *age.HybridIdentity:
		return id.Recipient().String(), SuiteHybrid, nil
	}
	// Unreachable with age v1.3.2, whose parser returns only the two types
	// above; its documentation reserves the right to return others.
	return "", "", domain.SecretsError(ErrIdentityUnreadable, "the age identity is of a kind morzer cannot use")
}

// GenerateIdentity makes a new identity of suite s, as the text of an identity
// file's key line, and its recipient.
//
// The machine's own identity file is sopsage's to write, with a key made here
// in the suite it is asked for (RFC 0077 §5.4).
func GenerateIdentity(s Suite) (identity, recipient string, err error) {
	switch s {
	case SuiteX25519:
		id, err := age.GenerateX25519Identity()
		if err != nil {
			return "", "", domain.SecretsError(err, "cannot generate an age identity")
		}
		return id.String(), id.Recipient().String(), nil
	case SuiteHybrid:
		id, err := age.GenerateHybridIdentity()
		if err != nil {
			return "", "", domain.SecretsError(err, "cannot generate an age identity")
		}
		return id.String(), id.Recipient().String(), nil
	}
	return "", "", domain.SecretsError(nil, "%q is not an age suite", s)
}
