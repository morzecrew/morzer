package sopsage_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0077 P1. A hybrid key is read wherever a key is read, and a set of
// recipients holding both suites is refused by every write before sops runs:
// sops encrypts to such a set, and the file it writes opens through the
// classical key alone.

// hybridIdentity writes a hybrid identity file the way an operator would.
func hybridIdentity(t *testing.T, path string) string {
	t.Helper()
	identity, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# hybrid\n"+identity+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	return public
}

// RFC 0077 P2. EnsureIdentity mints the machine key in the suite it is asked
// for, 0400, and refuses a name that is no suite without writing anything.
func TestEnsureIdentityMintsTheSuiteAsked(t *testing.T) {
	for _, suite := range []agecrypt.Suite{agecrypt.SuiteX25519, agecrypt.SuiteHybrid} {
		t.Run(string(suite), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "age", "identity")
			st := sopsage.New(infraexec.New(), filepath.Join(t.TempDir(), "secrets.sops.yaml"), path)
			public, err := st.EnsureIdentity(context.Background(), string(suite))
			if err != nil {
				t.Fatal(err)
			}
			if _, got, err := agecrypt.ParseRecipient(public); err != nil || got != suite {
				t.Errorf("minted a key of suite %q (%v), asked for %s", got, err, suite)
			}
			if read, err := sopsage.PublicKeyFromIdentityFile(path); err != nil || read != public {
				t.Errorf("the file reads back as another key (%v)", err)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o400 {
				t.Errorf("the identity is not 0400: %v %v", info.Mode(), err)
			}
		})
	}

	path := filepath.Join(t.TempDir(), "age", "identity")
	st := sopsage.New(infraexec.New(), filepath.Join(t.TempDir(), "secrets.sops.yaml"), path)
	if _, err := st.EnsureIdentity(context.Background(), "age-ssh"); err == nil {
		t.Error("a name that is no suite minted a key")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused suite left a file behind (%v)", err)
	}
}

func TestAHybridIdentityIsReadAsTheMachineKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "age", "identity")
	public := hybridIdentity(t, path)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	got, err := sopsage.PublicKeyFromIdentityFile(path)
	if err != nil {
		t.Fatalf("a hybrid identity was refused: %v", err)
	}
	if got != public {
		t.Errorf("read %d characters, not the %d of its recipient", len(got), len(public))
	}

	// EnsureIdentity refuses to replace an identity it cannot parse, so
	// before P1 a hybrid one stopped every command that needs the key.
	st := sopsage.New(infraexec.New(), filepath.Join(t.TempDir(), "secrets.sops.yaml"), path)
	ensured, err := st.EnsureIdentity(context.Background(), string(agecrypt.SuiteX25519))
	if err != nil || ensured != public {
		t.Errorf("EnsureIdentity answered %d characters (%v)", len(ensured), err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("the hybrid identity was replaced")
	}
}

func TestRecipientsMarksAHybridMachineKey(t *testing.T) {
	dir := t.TempDir()
	identity := filepath.Join(dir, "identity")
	machine := hybridIdentity(t, identity)
	other := hybridIdentity(t, filepath.Join(dir, "other"))

	file := filepath.Join(dir, "secrets.sops.yaml")
	writeSOPSHeader(t, file, other, machine)

	got, err := sopsage.New(infraexec.New(), file, identity).Recipients(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].PublicKey != machine || got[0].Kind != ports.RecipientMachine {
		t.Fatalf("the hybrid machine key is not listed first as the machine's: %d recipients", len(got))
	}
	if got[1].Kind != ports.RecipientOperator {
		t.Errorf("the other key reads as %q", got[1].Kind)
	}
}

// classicalStore is a scripted store whose state is encrypted to its own
// X25519 machine key and one other X25519 key, with nothing run yet.
func classicalStore(t *testing.T) (st *sopsage.Store, runner interface {
	Ran(string) bool
	CommandLines() string
}, file, machine string) {
	t.Helper()
	st, scripted, dir := scriptedStore(t, "")
	machine, err := sopsage.PublicKeyFromIdentityFile(filepath.Join(dir, "age", "identity"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := sopsage.GenerateIdentity(filepath.Join(dir, "other"))
	if err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(dir, "secrets.sops.yaml")
	writeSOPSHeader(t, file, machine, other)
	scripted.OnOutput("decrypt", `{"values":{"db_password":"old"}}`)
	return st, scripted, file, machine
}

func TestAMixedSetIsRefusedBeforeSOPSRuns(t *testing.T) {
	ctx := context.Background()
	pq := hybridIdentity(t, filepath.Join(t.TempDir(), "pq"))

	for name, write := range map[string]func(st *sopsage.Store, machine string) error{
		"adding a hybrid key to X25519 state": func(st *sopsage.Store, _ string) error {
			return st.AddRecipient(ctx, ports.Recipient{PublicKey: pq, Kind: ports.RecipientRecovery})
		},
		"replacing the set with a mixed one": func(st *sopsage.Store, machine string) error {
			return st.ReencryptFor(ctx, []ports.Recipient{
				{PublicKey: machine, Kind: ports.RecipientMachine},
				{PublicKey: pq, Kind: ports.RecipientRecovery},
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			st, runner, file, machine := classicalStore(t)
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}

			err = write(st, machine)
			if !errors.Is(err, agecrypt.ErrMixedSuites) {
				t.Fatalf("answered %v, not ErrMixedSuites", err)
			}
			// Not even the decrypt: the refusal comes before any work.
			if runner.Ran("sops") {
				t.Errorf("sops ran before the refusal:\n%s", runner.CommandLines())
			}
			after, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Error("the state was rewritten")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(file), "secrets.recipients.yaml")); err == nil {
				t.Error("annotations were written for a refused set")
			}
		})
	}

	t.Run("importing state encrypted to both suites", func(t *testing.T) {
		st, runner, file, machine := classicalStore(t)
		mixed := filepath.Join(t.TempDir(), "export.sops.yaml")
		writeSOPSHeader(t, mixed, machine, pq)
		state, err := os.ReadFile(mixed)
		if err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		err = st.ImportState(ctx, state)
		if !errors.Is(err, agecrypt.ErrMixedSuites) {
			t.Fatalf("answered %v, not ErrMixedSuites", err)
		}
		if runner.Ran("sops") {
			t.Errorf("sops ran:\n%s", runner.CommandLines())
		}
		after, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Error("the state was replaced by the mixed export")
		}
	})
}

// A set already mixed by hand is neither hybrid nor X25519, so adding a key of
// either suite keeps the refusal's own advice: remove the other suite's keys.
func TestAKeyAddedToAMixedSetIsNotToldTheSetIsHybrid(t *testing.T) {
	st, _, file, machine := classicalStore(t)
	pq := hybridIdentity(t, filepath.Join(t.TempDir(), "pq"))
	writeSOPSHeader(t, file, machine, pq)
	classical, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "another"))
	if err != nil {
		t.Fatal(err)
	}

	err = st.AddRecipient(context.Background(), ports.Recipient{PublicKey: classical, Kind: ports.RecipientOperator})
	if !errors.Is(err, agecrypt.ErrMixedSuites) {
		t.Fatalf("answered %v, not ErrMixedSuites", err)
	}
	if hint := domain.AsError(err).Hint; strings.Contains(hint, "this set is hybrid") ||
		!strings.Contains(hint, "remove the other suite's keys") {
		t.Errorf("a mixed set was given the hint %q", hint)
	}
}

// TestASetOnAMixedFileDoesNotRewriteIt: a file somebody mixed by hand, or with
// sops directly, is refused by the next write rather than re-encrypted to the
// same mixture under this manager's name.
func TestASetOnAMixedFileDoesNotRewriteIt(t *testing.T) {
	st, runner, dir := scriptedStore(t, "")
	machine, err := sopsage.PublicKeyFromIdentityFile(filepath.Join(dir, "age", "identity"))
	if err != nil {
		t.Fatal(err)
	}
	pq := hybridIdentity(t, filepath.Join(dir, "pq"))
	file := filepath.Join(dir, "secrets.sops.yaml")
	writeSOPSHeader(t, file, machine, pq)
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	runner.OnOutput("decrypt", `{"values":{"db_password":"old"}}`)

	err = st.Set(context.Background(), "db_password", domain.NewSecret("new"))
	if !errors.Is(err, agecrypt.ErrMixedSuites) {
		t.Fatalf("answered %v, not ErrMixedSuites", err)
	}
	if runner.Ran("--encrypt") {
		t.Errorf("sops encrypted to the mixture:\n%s", runner.CommandLines())
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("the mixed file was rewritten")
	}
}

// The hint for a key that is not one holds for both suites: a hybrid key cut
// short by a terminal is told what a hybrid key starts with, not that age
// keys are 62 characters, which only an X25519 key is.
func TestTheRefusalHintHoldsForEitherSuite(t *testing.T) {
	cut := hybridIdentity(t, filepath.Join(t.TempDir(), "identity"))[:120]
	err := sopsage.ValidateRecipient(cut)
	if err == nil {
		t.Fatal("a hybrid key cut short was accepted")
	}
	hint := domain.AsError(err).Hint
	if !strings.Contains(hint, "`age1pq1`") || strings.Contains(hint, "62 characters") {
		t.Errorf("the hint does not hold for a hybrid key: %q", hint)
	}
}
