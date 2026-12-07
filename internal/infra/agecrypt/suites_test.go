package agecrypt_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
)

// RFC 0077 P1: one parser, two suites. The suite is whichever of age's parsers
// accepted the key, so a key that only looks like one is refused, never filed
// under the suite its prefix suggests.

func hybrid(t *testing.T) (identity, public string) {
	t.Helper()
	identity, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	if err != nil {
		t.Fatal(err)
	}
	return identity, public
}

// hybridFile writes a hybrid identity where Decrypt can read it.
func hybridFile(t *testing.T) (path, public string) {
	t.Helper()
	identity, public := hybrid(t)
	path = filepath.Join(t.TempDir(), "identity")
	if err := os.WriteFile(path, []byte(identity+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, public
}

func TestParseRecipientNamesTheSuiteAgeAccepted(t *testing.T) {
	_, classical := identity(t)
	_, pq := hybrid(t)

	// The lengths are the premise of the fleet row's bound and of every
	// message that abbreviates a key, so a change in age shows here first.
	if len(classical) != 62 || len(pq) != 1959 {
		t.Fatalf("an X25519 recipient is %d characters and a hybrid one %d; "+
			"expected 62 and 1959", len(classical), len(pq))
	}

	for name, tc := range map[string]struct {
		key  string
		want agecrypt.Suite
	}{
		"an X25519 recipient":            {classical, agecrypt.SuiteX25519},
		"a hybrid recipient":             {pq, agecrypt.SuiteHybrid},
		"a hybrid recipient with spaces": {"  " + pq + "\n", agecrypt.SuiteHybrid},
	} {
		t.Run(name, func(t *testing.T) {
			r, suite, err := agecrypt.ParseRecipient(tc.key)
			if err != nil {
				t.Fatal(err)
			}
			if suite != tc.want || r == nil {
				t.Errorf("suite %q, recipient %v; want %q", suite, r, tc.want)
			}
		})
	}

	// A changed last character breaks the bech32 checksum and nothing
	// else, so only a real parse can tell it from the key it was.
	flip := func(k string) string {
		last := byte('q')
		if k[len(k)-1] == last {
			last = 'p'
		}
		return k[:len(k)-1] + string(last)
	}
	for name, key := range map[string]string{
		"nothing":                      "",
		"a typo":                       "age1-this-is-a-typo",
		"the hybrid prefix alone":      "age1pq1",
		"a hybrid key with a bad sum":  flip(pq),
		"a truncated hybrid key":       pq[:len(pq)-1],
		"an X25519 key with a bad sum": flip(classical),
		"an upper-case X25519 key":     strings.ToUpper(classical),
		"an upper-case hybrid key":     strings.ToUpper(pq),
		"an SSH key":                   "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			r, suite, err := agecrypt.ParseRecipient(key)
			if err == nil {
				t.Fatalf("accepted as %q", suite)
			}
			if suite != "" || r != nil {
				t.Errorf("a refusal still answered suite %q, recipient %v", suite, r)
			}
		})
	}
}

func TestValidateSetRefusesWhatOneSuiteCannotHold(t *testing.T) {
	_, x1 := identity(t)
	_, x2 := identity(t)
	_, h1 := hybrid(t)
	_, h2 := hybrid(t)

	for name, tc := range map[string]struct {
		keys []string
		want agecrypt.Suite
	}{
		"one X25519 key":   {[]string{x1}, agecrypt.SuiteX25519},
		"two X25519 keys":  {[]string{x1, x2}, agecrypt.SuiteX25519},
		"one hybrid key":   {[]string{h1}, agecrypt.SuiteHybrid},
		"two hybrid keys":  {[]string{h1, h2}, agecrypt.SuiteHybrid},
		"spaces around it": {[]string{" " + h1, h2 + "\n"}, agecrypt.SuiteHybrid},
	} {
		t.Run(name, func(t *testing.T) {
			suite, err := agecrypt.ValidateSet(tc.keys)
			if err != nil {
				t.Fatal(err)
			}
			if suite != tc.want {
				t.Errorf("suite %q; want %q", suite, tc.want)
			}
		})
	}

	for name, tc := range map[string]struct {
		keys  []string
		mixed bool
	}{
		"nothing":                     {nil, false},
		"an empty list":               {[]string{}, false},
		"a key twice":                 {[]string{x1, x2, x1}, false},
		"a key twice, once spaced":    {[]string{h1, " " + h1}, false},
		"a key that is not one":       {[]string{x1, "age1-typo"}, false},
		"X25519, then hybrid":         {[]string{x1, h1}, true},
		"hybrid, then X25519":         {[]string{h1, x1}, true},
		"one hybrid among two X25519": {[]string{x1, x2, h1}, true},
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			suite, err := agecrypt.ValidateSet(tc.keys)
			if err == nil {
				t.Fatalf("accepted as %q", suite)
			}
			if got := errors.Is(err, agecrypt.ErrMixedSuites); got != tc.mixed {
				t.Errorf("errors.Is(err, ErrMixedSuites) = %v, want %v: %v", got, tc.mixed, err)
			}
			if !tc.mixed {
				return
			}
			msg := err.Error()
			for _, s := range []agecrypt.Suite{agecrypt.SuiteX25519, agecrypt.SuiteHybrid} {
				if !strings.Contains(msg, string(s)) {
					t.Errorf("the refusal does not name %s: %v", s, err)
				}
			}
			for _, k := range tc.keys {
				if strings.Contains(msg, k) {
					t.Errorf("the refusal quotes a %d-character key whole", len(k))
				}
			}
			if !strings.Contains(domain.AsError(err).Hint, "remove") {
				t.Errorf("hint %q does not say what to do", domain.AsError(err).Hint)
			}
		})
	}
}

func TestPublicKeyFromIdentityReadsEitherSuite(t *testing.T) {
	path, x := identity(t)
	classical, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pqIdentity, pq := hybrid(t)

	for name, tc := range map[string]struct {
		data  string
		key   string
		suite agecrypt.Suite
	}{
		"an X25519 identity file": {string(classical), x, agecrypt.SuiteX25519},
		"a hybrid identity":       {pqIdentity + "\n", pq, agecrypt.SuiteHybrid},
		"a hybrid identity file":  {"# created by hand\n\n" + pqIdentity + "\n", pq, agecrypt.SuiteHybrid},
	} {
		t.Run(name, func(t *testing.T) {
			key, suite, err := agecrypt.PublicKeyFromIdentity([]byte(tc.data))
			if err != nil {
				t.Fatal(err)
			}
			if key != tc.key || suite != tc.suite {
				t.Errorf("got %d characters of %q; want the %d of %q", len(key), suite, len(tc.key), tc.suite)
			}
		})
	}

	var xSecret string
	for _, line := range strings.Split(string(classical), "\n") {
		if strings.HasPrefix(line, "AGE-SECRET-KEY-") {
			xSecret = line
		}
	}
	for name, secret := range map[string]string{"X25519": xSecret, "hybrid": pqIdentity} {
		t.Run("a damaged "+name+" identity is not quoted back", func(t *testing.T) {
			if secret == "" {
				t.Fatal("no secret key line to damage")
			}
			for _, damaged := range []string{" " + secret, secret[:len(secret)-1]} {
				key, suite, err := agecrypt.PublicKeyFromIdentity([]byte(damaged + "\n"))
				if err == nil {
					t.Fatalf("a damaged identity produced %q of %q", key, suite)
				}
				if tail := secret[len(secret)-20:]; strings.Contains(err.Error(), tail) {
					t.Errorf("the failure printed part of the private key: %v", err)
				}
			}
		})
	}

	for name, data := range map[string]string{
		"nothing":       "",
		"only comments": "# public key: " + x + "\n",
		"a recipient":   pq + "\n",
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			if key, _, err := agecrypt.PublicKeyFromIdentity([]byte(data)); err == nil {
				t.Errorf("produced %q", key)
			}
		})
	}
}

func TestGenerateIdentityMakesAKeyOfTheSuiteAsked(t *testing.T) {
	for _, s := range []agecrypt.Suite{agecrypt.SuiteX25519, agecrypt.SuiteHybrid} {
		identity, public, err := agecrypt.GenerateIdentity(s)
		if err != nil {
			t.Fatal(err)
		}
		key, suite, err := agecrypt.PublicKeyFromIdentity([]byte(identity))
		if err != nil || key != public || suite != s {
			t.Errorf("%s: the identity reads back as %q of %q (%v)", s, key, suite, err)
		}
	}
	if _, _, err := agecrypt.GenerateIdentity("age-ssh"); err == nil {
		t.Error("an identity was generated for a suite that does not exist")
	}
}

func TestEncryptRefusesAMixedSetBeforeWritingAByte(t *testing.T) {
	_, x := identity(t)
	_, pq := hybrid(t)

	var out bytes.Buffer
	err := agecrypt.Encrypt(&out, strings.NewReader("data"), []string{x, pq})
	if !errors.Is(err, agecrypt.ErrMixedSuites) {
		t.Fatalf("encrypting to two suites answered %v, not ErrMixedSuites", err)
	}
	if out.Len() != 0 {
		t.Errorf("%d bytes were written before the refusal", out.Len())
	}
}

func TestEveryHybridRecipientCanOpenIt(t *testing.T) {
	first, firstPub := hybridFile(t)
	second, secondPub := hybridFile(t)
	const plaintext = "hybrid backup contents"

	var sealed bytes.Buffer
	if err := agecrypt.Encrypt(&sealed, strings.NewReader(plaintext), []string{firstPub, secondPub}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{first, second} {
		var out bytes.Buffer
		if err := agecrypt.Decrypt(&out, bytes.NewReader(sealed.Bytes()), key); err != nil {
			t.Fatal(err)
		}
		if out.String() != plaintext {
			t.Errorf("decrypted %q", out.String())
		}
	}
}

// TestAKeyListedTwiceStillEncrypts: a backup takes its set from the secret
// state's header, and 0.23 encrypted to a key that appeared there twice. The
// set check refuses a repeat, so Encrypt drops repeats before it, and no
// backup that worked on 0.23 starts failing on one (RFC 0077 log, E7).
func TestAKeyListedTwiceStillEncrypts(t *testing.T) {
	key, public := identity(t)

	var sealed bytes.Buffer
	if err := agecrypt.Encrypt(&sealed, strings.NewReader("data"), []string{public, " " + public, public}); err != nil {
		t.Fatalf("a repeated recipient failed the backup: %v", err)
	}
	var out bytes.Buffer
	if err := agecrypt.Decrypt(&out, bytes.NewReader(sealed.Bytes()), key); err != nil || out.String() != "data" {
		t.Errorf("decrypted %q (%v)", out.String(), err)
	}
}

// TestTheFleetRowBoundHoldsEverySuite: the row's age_recipient is bounded at
// domain.MaxAgeRecipient, which has to hold a recipient of every suite this
// package parses, and need hold nothing longer.
func TestTheFleetRowBoundHoldsEverySuite(t *testing.T) {
	longest := 0
	for _, s := range []agecrypt.Suite{agecrypt.SuiteX25519, agecrypt.SuiteHybrid} {
		_, public, err := agecrypt.GenerateIdentity(s)
		if err != nil {
			t.Fatal(err)
		}
		longest = max(longest, len(public))
	}
	if domain.MaxAgeRecipient != longest {
		t.Errorf("the row bounds age_recipient at %d bytes; the longest recipient is %d",
			domain.MaxAgeRecipient, longest)
	}
}
