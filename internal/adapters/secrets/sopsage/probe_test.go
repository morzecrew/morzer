package sopsage_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
)

// stubSOPS stands in for a sops binary: encrypt writes a header naming the
// keys it was given, unless header says otherwise, and decrypt answers with
// decrypt. The real one is measured by the contract suite.
type stubSOPS struct {
	header     func(keys string) string
	decrypt    func() (infraexec.Result, error)
	encryptErr error
	ran        *[]string
}

func (s stubSOPS) Look(name string) (string, error) { return "/usr/bin/" + name, nil }

func (s stubSOPS) Run(_ context.Context, cmd infraexec.Command) (infraexec.Result, error) {
	*s.ran = append(*s.ran, strings.Join(cmd.Argv, " "))
	if i := slices.Index(cmd.Argv, "--age"); i >= 0 {
		if s.encryptErr != nil {
			return infraexec.Result{}, s.encryptErr
		}
		keys := cmd.Argv[i+1]
		if s.header != nil {
			keys = s.header(keys)
		}
		var b strings.Builder
		b.WriteString("values:\n    first: ENC[AES256_GCM,data:abc,iv:def,tag:ghi,type:str]\nsops:\n    age:\n")
		for _, k := range strings.Split(keys, ",") {
			b.WriteString("        - recipient: " + k + "\n          enc: |\n            x\n")
		}
		return infraexec.Result{Stdout: b.String()}, nil
	}
	return s.decrypt()
}

const probeValues = `{"values":{"first":"probe-value-one","second":"probe-value-two"}}`

func TestTheProbeSaysWhichStepFailed(t *testing.T) {
	other := hybridIdentity(t, filepath.Join(t.TempDir(), "other"))
	roundTrip := func() (infraexec.Result, error) { return infraexec.Result{Stdout: probeValues}, nil }

	// decryptsOnce opens the first document and refuses the next.
	decryptsOnce := func() func() (infraexec.Result, error) {
		calls := 0
		return func() (infraexec.Result, error) {
			if calls++; calls > 1 {
				return infraexec.Result{}, errors.New("no identity matched")
			}
			return roundTrip()
		}
	}

	for name, tc := range map[string]struct {
		stub stubSOPS
		says string
		runs int
	}{
		"a sops that cannot encrypt to a hybrid key": {
			stub: stubSOPS{decrypt: roundTrip, encryptErr: errors.New("unknown recipient type")},
			says: "did not encrypt", runs: 1,
		},
		"a sops that cannot decrypt what it re-encrypted": {
			stub: stubSOPS{decrypt: decryptsOnce()},
			says: "did not decrypt", runs: 4,
		},
		"a sops that round-trips a hybrid key": {stub: stubSOPS{decrypt: roundTrip}},
		"a header naming another key": {
			stub: stubSOPS{decrypt: roundTrip, header: func(keys string) string { return keys + "," + other }},
			says: "header",
		},
		"a sops that cannot decrypt": {
			stub: stubSOPS{decrypt: func() (infraexec.Result, error) { return infraexec.Result{}, errors.New("no identity matched") }},
			says: "decrypt",
		},
		"a sops that decrypts something else": {
			stub: stubSOPS{decrypt: func() (infraexec.Result, error) {
				return infraexec.Result{Stdout: `{"values":{"first":"probe-value-one","second":"other"}}`}, nil
			}},
			says: "not what was encrypted",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var ran []string
			tc.stub.ran = &ran
			dir, tmp := t.TempDir(), t.TempDir()
			t.Setenv("TMPDIR", tmp)
			st := sopsage.New(tc.stub, filepath.Join(dir, "secrets.sops.yaml"), filepath.Join(dir, "identity"))

			probe := st.ProbeHybrid(context.Background())
			if tc.says == "" {
				if !probe.Verified || probe.Problem != "" {
					t.Fatalf("not verified: %q", probe.Problem)
				}
			} else {
				if probe.Verified {
					t.Fatal("verified")
				}
				if !strings.Contains(probe.Problem, tc.says) {
					t.Errorf("the problem does not say %q: %q", tc.says, probe.Problem)
				}
			}
			// The step it stopped at: encrypt, decrypt, encrypt, decrypt.
			if tc.runs != 0 && len(ran) != tc.runs {
				t.Errorf("the probe stopped after %d sops runs, not %d: %q", len(ran), tc.runs, ran)
			}
			if len(ran) == 0 || !strings.Contains(ran[0], "age1pq1") {
				t.Errorf("the probe did not encrypt to a hybrid key: %q", ran)
			}
			// Nothing of the installation's is touched, and nothing of the
			// probe's is left behind.
			for _, d := range []string{dir, tmp} {
				if entries, _ := os.ReadDir(d); len(entries) != 0 {
					t.Errorf("the probe left %v in %s", entries, d)
				}
			}
		})
	}
}
