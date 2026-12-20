package ports_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A release reference is operator input, and the one place a wrong answer is
// dangerous: plaintext http would fetch code over a channel anyone can rewrite.
func TestParseRefAcceptsEverySupportedForm(t *testing.T) {
	cases := map[string]struct{ scheme, location string }{
		"./bundle":                          {"file", "./bundle"},
		"/opt/demo/1.2.0":                   {"file", "/opt/demo/1.2.0"},
		"bundle-1.2.0.tar.zst":              {"file", "bundle-1.2.0.tar.zst"},
		"file:///opt/demo":                  {"file", "/opt/demo"},
		"file://localhost/opt/demo":         {"file", "/opt/demo"},
		"file://LOCALHOST/opt/demo":         {"file", "/opt/demo"},
		"https://example.com/b.tar.zst":     {"https", "example.com/b.tar.zst"},
		"oci://registry.example/demo:1.2.0": {"oci", "registry.example/demo:1.2.0"},
		// A scheme is case-insensitive, and what follows it is the
		// location whatever case it was written in.
		"HTTPS://example.com/b.tar.zst":     {"https", "example.com/b.tar.zst"},
		"Oci://registry.example/demo:1.2.0": {"oci", "registry.example/demo:1.2.0"},
	}

	for input, want := range cases {
		t.Run(input, func(t *testing.T) {
			ref, err := ports.ParseRef(input)
			if err != nil {
				t.Fatalf("ParseRef(%q): %v", input, err)
			}
			if ref.Scheme != want.scheme || ref.Location != want.location {
				t.Errorf("got {%s, %s}, want {%s, %s}",
					ref.Scheme, ref.Location, want.scheme, want.location)
			}
		})
	}
}

// TestParseRefRefusesPlaintextHTTP is the one refusal here that is a security
// property: a bundle fetched over http is code fetched over a channel anyone
// on the path can rewrite.
func TestParseRefRefusesPlaintextHTTP(t *testing.T) {
	_, err := ports.ParseRef("http://example.com/bundle.tar.zst")
	if err == nil {
		t.Fatal("a plaintext http reference was accepted")
	}
	// The hint has to offer a way forward, or an operator just reaches for
	// a flag that does not exist.
	hint := domain.AsError(err).Hint
	if !strings.Contains(hint, "https") {
		t.Errorf("the refusal does not offer an alternative: %q", hint)
	}
}

func TestParseRefRefusesWhatItCannotUse(t *testing.T) {
	for _, input := range []string{
		"",
		"   ",
		"ftp://example.com/bundle",
		"s3://bucket/bundle",
		// Two slashes, so "home" parses as a URL host. Dropping it would
		// resolve to /user/bundle -- a different path than was written.
		"file://home/user/bundle",
		// localhost with a port is not the local filesystem.
		"file://localhost:8080/opt/demo",
	} {
		if _, err := ports.ParseRef(input); err == nil {
			t.Errorf("ParseRef(%q) was accepted", input)
		}
	}
}

// A refusal quotes the reference so the operator can see what is wrong with it,
// and the update timer writes refusals to the journal: a password in the
// reference must not ride along.
func TestParseRefRefusalsWithholdThePassword(t *testing.T) {
	for _, input := range []string{
		// Does not parse, so where the userinfo ends is unknown.
		"https://user:hunter2%zz@releases.example/demo.tar.zst",
		"http://user:hunter2@releases.example/demo.tar.zst",
		"file://user:hunter2@host/opt/demo",
		// A registry takes its credentials from `docker login`, and a
		// password in the reference only ever reached error messages.
		"oci://user:hunter2@registry.example/demo/bundle:1.2.0",
	} {
		_, err := ports.ParseRef(input)
		if err == nil {
			t.Fatalf("ParseRef(%q) was accepted", input)
		}
		e := domain.AsError(err)
		if text := err.Error() + e.Hint; strings.Contains(text, "hunter2") {
			t.Errorf("ParseRef(%q) refusal carries the password: %s", input, text)
		}
	}

	_, err := ports.ParseRef("https://user:hunter2%zz@releases.example/demo.tar.zst")
	if !strings.Contains(err.Error(), "invalid release reference") {
		t.Errorf("the refusal no longer says the reference does not parse: %v", err)
	}
	// The parser quotes the escape it rejects, and inside userinfo that
	// escape is part of the password.
	_, err = ports.ParseRef("https://user:s3%crt@releases.example/demo.tar.zst")
	if strings.Contains(err.Error(), "%cr") {
		t.Errorf("the refusal carries part of the password: %v", err)
	}
	// Without userinfo there is nothing to withhold, and the operator needs
	// to see what does not parse.
	_, err = ports.ParseRef("https://releases.example/%zz")
	if !strings.Contains(err.Error(), "releases.example/%zz") {
		t.Errorf("a reference with nothing to withhold is not shown: %v", err)
	}
}

func TestRefRoundTripsThroughItsString(t *testing.T) {
	cases := []string{
		"./bundle",
		"https://example.com/b.tar.zst",
		"oci://registry.example/demo:1.2.0",
	}
	for _, input := range cases {
		ref, err := ports.ParseRef(input)
		if err != nil {
			t.Fatal(err)
		}
		// A reference printed into an error message or a journal entry
		// has to be the one an operator typed, or it is not a reference
		// they can act on.
		again, err := ports.ParseRef(ref.String())
		if err != nil {
			t.Fatalf("%q did not survive a round trip: %v", input, err)
		}
		if again.Scheme != ref.Scheme || again.Location != ref.Location {
			t.Errorf("%q round-tripped to {%s, %s}", input, again.Scheme, again.Location)
		}
	}
}

// TestCredentialsPrintWhatIsSetAndNeverWhatItIs.
//
// These are live credentials in ordinary string fields, so a %+v while
// diagnosing a failed push -- the moment somebody is most likely to reach for
// one -- printed the private key into the log.
func TestCredentialsPrintWhatIsSetAndNeverWhatItIs(t *testing.T) {
	ref := ports.TargetRef{
		Scheme: "ssh", Host: "backups.example", Path: "/srv/backups",
		Credentials: ports.TargetCredentials{
			PrivateKey:      "-----BEGIN OPENSSH PRIVATE KEY-----\nMIIEpAIBAAK\n",
			Passphrase:      "correct horse battery staple",
			SecretAccessKey: "wJalrXUtnFEMI",
			Region:          "eu-central-1",
		},
	}

	// Every verb somebody reaches for, including the ones fmt applies to
	// nested fields.
	for _, printed := range []string{
		fmt.Sprintf("%v", ref),
		fmt.Sprintf("%+v", ref),
		fmt.Sprintf("%#v", ref),
		ref.Credentials.String(),
	} {
		for _, secret := range []string{
			"MIIEpAIBAAK", "correct horse battery staple", "wJalrXUtnFEMI",
		} {
			if strings.Contains(printed, secret) {
				t.Errorf("a credential was printed:\n%s", printed)
			}
		}
	}

	// What it does say is which credentials are configured, which is the
	// part a diagnosis actually needs.
	summary := ref.Credentials.String()
	for _, want := range []string{"private_key=<set>", "passphrase=<set>", "region=eu-central-1"} {
		if !strings.Contains(summary, want) {
			t.Errorf("the summary does not say %q: %s", want, summary)
		}
	}
	if got := (ports.TargetCredentials{}).String(); got != "TargetCredentials{}" {
		t.Errorf("empty credentials print as %q", got)
	}

	// And through encoding/json, which String does not reach. The fields
	// carry json tags because they are read from a secret document, so any
	// marshal of a ref -- a --json envelope, a captured event -- would
	// otherwise carry the private key with it.
	encoded, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{
		"MIIEpAIBAAK", "correct horse battery staple", "wJalrXUtnFEMI",
	} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("a credential was serialised:\n%s", encoded)
		}
	}
	// An endpoint is a URL, and a URL can carry userinfo -- a credential
	// wearing a hostname, which the summary printed verbatim.
	//
	// Including in the bare "host:port" form the S3 adapter also accepts:
	// url.Parse finds no authority there and reads "key:s3cr3t@host" as the
	// scheme "key" with an opaque tail, so the password never lands in
	// parsed.User and the redaction used to return the string untouched.
	for _, endpoint := range []string{
		"https://key:s3cr3t@minio.example:9000",
		"key:s3cr3t@minio.example:9000",
		"//key:s3cr3t@minio.example:9000",
	} {
		withUser := ports.TargetCredentials{Endpoint: endpoint}
		for _, printed := range []string{withUser.String(), string(mustJSON(t, withUser))} {
			if strings.Contains(printed, "s3cr3t") {
				t.Errorf("the password in %q was printed: %s", endpoint, printed)
			}
			if !strings.Contains(printed, "minio.example") {
				t.Errorf("the host an operator needs for a diagnosis was dropped: %s", printed)
			}
		}
	}

	// A plain endpoint keeps every character: this redacts userinfo, it does
	// not blanket-hide the one field a misrouted backup is diagnosed from.
	// The addresses are here because url.Parse rejects a bare one outright
	// -- "first path segment in URL cannot contain colon" -- and answering
	// that with "<set>" costs the operator the host and port while hiding
	// nothing.
	for _, endpoint := range []string{
		"minio.example:9000", "192.168.1.10:9000", "[::1]:9000", "[fe80::1]:9000",
	} {
		got := ports.TargetCredentials{Endpoint: endpoint}.String()
		if !strings.Contains(got, endpoint) {
			t.Errorf("a bare endpoint with no userinfo was mangled: %q printed as %s",
				endpoint, got)
		}
	}

	// And an address that does carry userinfo is still redacted, host kept.
	addressed := ports.TargetCredentials{Endpoint: "key:s3cr3t@[::1]:9000"}.String()
	if strings.Contains(addressed, "s3cr3t") {
		t.Errorf("the password in an address endpoint was printed: %s", addressed)
	}
	if !strings.Contains(addressed, "[::1]:9000") {
		t.Errorf("the address an operator needs for a diagnosis was dropped: %s", addressed)
	}

	// A full URL that url.Parse rejects must not be re-read as a bare
	// endpoint: behind "//" it becomes the host "https:" with the credential
	// in the path, so the userinfo is invisible and the string would be
	// printed whole. Nothing here is diagnosable anyway -- an endpoint this
	// malformed will not connect -- so the safe answer is the only answer.
	for _, endpoint := range []string{
		"https://key:s3cr3t@minio.example:notaport", // invalid port
		"http://key:s3cr3t@minio example",           // space in the host
		"https:/key:s3cr3t@minio.example",           // one slash, an opaque parse
	} {
		got := ports.TargetCredentials{Endpoint: endpoint}.String()
		if strings.Contains(got, "s3cr3t") {
			t.Errorf("a malformed URL leaked its password: %q printed as %s",
				endpoint, got)
		}
	}

	// The shape survives: which credentials are configured is what a
	// consumer legitimately reports.
	for _, want := range []string{`"private_key":"[redacted]"`, `"region":"eu-central-1"`} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("the envelope does not carry %s:\n%s", want, encoded)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestUnitStateFailedIsTheOneStateThatMatters(t *testing.T) {
	if !(ports.UnitState{Active: "failed"}).Failed() {
		t.Error("a failed unit does not report itself failed")
	}
	for _, active := range []string{"active", "inactive", "activating", ""} {
		if (ports.UnitState{Active: active}).Failed() {
			t.Errorf("a unit that is %q was reported failed", active)
		}
	}
}

func TestExitResultOK(t *testing.T) {
	if !(ports.ExitResult{ExitCode: 0}).OK() {
		t.Error("exit 0 is not OK")
	}
	// 2 is "nothing to do" under the hook ABI, and is still not OK here:
	// the caller decides what a non-zero exit means, not this type.
	for _, code := range []int{1, 2, 137} {
		if (ports.ExitResult{ExitCode: code}).OK() {
			t.Errorf("exit %d reported OK", code)
		}
	}
}

func TestBackupRefIsZeroWhenNothingWasTaken(t *testing.T) {
	if !(ports.BackupRef{}).IsZero() {
		t.Error("an empty backup reference does not report itself zero")
	}
	if (ports.BackupRef{ID: "bk_01"}).IsZero() {
		t.Error("a backup with an id reported itself zero")
	}
}

// TestHookEnvVarsAlwaysCarriesDryRun pins the ABI rule a hook depends on:
// testing for the variable's presence rather than its value must not mutate
// during a plan.
func TestHookEnvVarsAlwaysCarriesDryRun(t *testing.T) {
	for _, dry := range []bool{true, false} {
		vars := ports.HookEnvVars(ports.HookEnv{Product: "demo", DryRun: dry})
		if _, ok := vars["DEMO_DRY_RUN"]; !ok {
			t.Errorf("DRY_RUN is absent when DryRun=%v, so a hook testing for it would mutate", dry)
		}
	}
}

// Every declared parameter reaches a hook, an empty one too, as it reaches
// Compose: a hook under `set -u` reading a parameter that defaults to empty
// must not fail as if it were undeclared (#368).
func TestHookEnvVarsCarriesEveryParameter(t *testing.T) {
	vars := ports.HookEnvVars(ports.HookEnv{Product: "demo", Parameters: map[string]string{"listen": "", "http_port": "80"}})
	if value, ok := vars["DEMO_PARAM_LISTEN"]; !ok || value != "" {
		t.Errorf("DEMO_PARAM_LISTEN = %q, present %v; want present and empty", value, ok)
	}
	if vars["DEMO_PARAM_HTTP_PORT"] != "80" {
		t.Errorf("DEMO_PARAM_HTTP_PORT = %q", vars["DEMO_PARAM_HTTP_PORT"])
	}
}

func TestHookEnvPrefixSurvivesAnAwkwardProductName(t *testing.T) {
	cases := map[string]string{
		"demo":   "DEMO",
		"web-ui": "WEB_UI",
		"a.b":    "A_B",
		"":       "PRODUCT", // a fallback, so a variable is never named "_X"
	}
	for product, want := range cases {
		if got := (ports.HookEnv{Product: product}).Prefix(); got != want {
			t.Errorf("Prefix(%q) = %q, want %q", product, got, want)
		}
	}
}

// TestEveryValidProductNameIsAUsableVariablePrefix is the other half of that
// rule, and the reason domain.ValidateProductName refuses a leading digit.
//
// The product name is not only a path component: uppercased, it is the
// namespace of every variable a hook reads and every ${...} a Compose file
// interpolates. A name like "3cx" yields ${3CX_PARAM_...}, which no POSIX shell
// and no Compose file can reference -- so each parameter falls back to its `:-`
// default and the deployment comes up configured with none of the operator's
// values, silently.
func TestEveryValidProductNameIsAUsableVariablePrefix(t *testing.T) {
	// POSIX: a name is a letter or underscore, then letters, digits and
	// underscores.
	usable := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	for _, name := range []string{"demo", "my-product", "product2", "a", "x-9-y"} {
		if err := domain.ValidateProductName(name); err != nil {
			t.Fatalf("%q is meant to be a valid product name: %v", name, err)
		}
		prefix := (ports.HookEnv{Product: name}).Prefix()
		if !usable.MatchString(prefix) {
			t.Errorf("%q is accepted but yields ${%s_...}, which nothing can interpolate",
				name, prefix)
		}
	}

	for _, name := range []string{"3cx", "2fa-portal", "9"} {
		if err := domain.ValidateProductName(name); err == nil {
			t.Errorf("%q is accepted, and its prefix %q cannot name a variable",
				name, (ports.HookEnv{Product: name}).Prefix())
		}
	}
}

func TestHookEnvVarsOmitsWhatIsNotSet(t *testing.T) {
	vars := ports.HookEnvVars(ports.HookEnv{Product: "demo"})

	// An empty value would be indistinguishable from a real one, and a hook
	// using `${VAR:?}` needs absence to mean absence.
	if _, ok := vars["DEMO_BACKUP_DIR"]; ok {
		t.Error("an unset directory was exported as an empty variable")
	}
	if vars["DEMO_PRODUCT"] != "demo" {
		t.Errorf("the product is not exported: %v", vars["DEMO_PRODUCT"])
	}
}

// TestHookEnvVarsCarriesTheDomains as Compose and the templates do: the
// canonical first, every one, and the public URL, and none of them with no
// domain. A migration service keeps RFC 0018 decision 18's set.
func TestHookEnvVarsCarriesTheDomains(t *testing.T) {
	env := ports.HookEnv{
		Product: "demo", Domains: []string{"a.test", "b.test"}, URL: "https://a.test",
	}
	vars := ports.HookEnvVars(env)
	for name, want := range map[string]string{
		"DEMO_DOMAIN": "a.test", "DEMO_DOMAINS": "a.test,b.test", "DEMO_URL": "https://a.test",
	} {
		if vars[name] != want {
			t.Errorf("%s = %q, want %q", name, vars[name], want)
		}
	}

	service := ports.ServiceEnvVars(env)
	none := ports.HookEnvVars(ports.HookEnv{Product: "demo"})
	for _, name := range []string{"DEMO_DOMAIN", "DEMO_DOMAINS", "DEMO_URL"} {
		if _, ok := none[name]; ok {
			t.Errorf("%s is set for an installation with no domain", name)
		}
		if _, ok := service[name]; ok {
			t.Errorf("%s reached a migration service", name)
		}
	}
}

// A hook is told the platform and architecture it runs on, and the runtime
// the installation runs under (RFC 0080 decision 3).
func TestHookEnvVarsCarriesTheHostAndTheRuntime(t *testing.T) {
	vars := ports.HookEnvVars(ports.HookEnv{
		Product: "demo", Platform: "darwin", Architecture: "arm64", Runtime: "compose",
	})
	for name, want := range map[string]string{
		"DEMO_PLATFORM": "darwin", "DEMO_ARCHITECTURE": "arm64", "DEMO_RUNTIME": "compose",
	} {
		if vars[name] != want {
			t.Errorf("%s = %q, want %q", name, vars[name], want)
		}
	}
}

// A container is not told the host: on a Mac it is a Linux process in Docker
// Desktop's VM, so the host's platform is the wrong answer in there (RFC 0080
// decision 9). Nor is the set a migration service may receive any wider.
func TestAServiceIsNotToldTheHost(t *testing.T) {
	service := ports.ServiceEnvVars(ports.HookEnv{
		Product: "demo", Platform: "darwin", Architecture: "arm64", Runtime: "compose",
	})
	for _, name := range []string{"DEMO_PLATFORM", "DEMO_ARCHITECTURE", "DEMO_RUNTIME"} {
		if _, ok := service[name]; ok {
			t.Errorf("%s reached a migration service", name)
		}
	}
	for _, name := range ports.ServiceEnvNames("demo") {
		if strings.HasSuffix(name, "_PLATFORM") || strings.HasSuffix(name, "_ARCHITECTURE") || strings.HasSuffix(name, "_RUNTIME") {
			t.Errorf("a migration service may receive %s", name)
		}
	}
}

// The two service-state predicates are conservative in opposite directions, and
// that is the point rather than an inconsistency.
//
// OccupiesVolume decides whether writing is safe, so an unrecognised state must
// count as occupied and refuse. Quiescible decides whether a service can be
// stopped *and put back*, so an unrecognised state must not be touched.
// Collapsing them into one predicate is how `removing` -- which occupies a
// volume but cannot be started again -- turned a transient state into a failed
// backup claiming the deployment was down.
func TestTheTwoServiceStatePredicatesAreConservativeInOppositeDirections(t *testing.T) {
	cases := []struct {
		state      string
		occupies   bool
		quiescible bool
	}{
		{ports.StateRunning, true, true},
		{ports.StatePaused, true, true},
		{ports.StateRestarting, true, true},
		{ports.StateRemoving, true, false},
		{ports.StateExited, false, false},
		{ports.StateCreated, false, false},
		{ports.StateDead, false, false},
		{"", false, false},
		{"  RUNNING  ", true, true},
		// A state no version of this manager has seen.
		{"hibernating", true, false},
	}

	for _, c := range cases {
		s := ports.ServiceState{Name: "app", State: c.state}
		if got := s.OccupiesVolume(); got != c.occupies {
			t.Errorf("OccupiesVolume(%q) = %v, want %v -- an unrecognised state "+
				"must refuse a restore", c.state, got, c.occupies)
		}
		if got := s.Quiescible(); got != c.quiescible {
			t.Errorf("Quiescible(%q) = %v, want %v -- an unrecognised state "+
				"must not be stopped", c.state, got, c.quiescible)
		}
	}
}

// An unhealthy container still holds its files open. Running() is about whether
// the product is serving; OccupiesVolume is about whether its data can be
// written underneath it, and they are not the same question.
func TestAnUnhealthyServiceStillOccupiesItsVolume(t *testing.T) {
	s := ports.ServiceState{Name: "app", State: ports.StateRunning, Health: ports.HealthUnhealthy}

	if s.Running() {
		t.Fatal("the fixture is not the state under test")
	}
	if !s.OccupiesVolume() {
		t.Error("an unhealthy container was treated as having released its volume, " +
			"so a restore would untar over files it still holds open")
	}
}

// TestUnderKeepsTheTargetTheOperatorNamed. A target narrowed to an
// installation's prefix is still the target the operator configured in every
// message, and its path is the prefix below theirs.
func TestUnderKeepsTheTargetTheOperatorNamed(t *testing.T) {
	for raw, path := range map[string]string{
		"file:///mnt/backups/":        "/mnt/backups/backups/demo/inst_01A",
		"s3://bucket/fleet":           "/bucket/fleet/backups/demo/inst_01A",
		"ssh://backup@host/srv/media": "/srv/media/backups/demo/inst_01A",
	} {
		ref, err := ports.TargetURL(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		under := ref.Under("backups/demo/inst_01A")
		if under.Path != path {
			t.Errorf("%s: path %q, want %q", raw, under.Path, path)
		}
		if under.String() != ref.String() {
			t.Errorf("%s: names %q, want %q", raw, under.String(), ref.String())
		}
		if under.Scheme != ref.Scheme || under.Host != ref.Host || under.User != ref.User {
			t.Errorf("%s: became another target: %+v", raw, under)
		}
	}
}

// Without a restore hook a restore puts back the volumes alone, so a backup
// that holds none is refused whatever is selected, naming what it holds: the
// backup engine refused it only once the services were stopped (#814).
func TestARestoreWithNoHookOfABackupWithNoVolumesIsRefused(t *testing.T) {
	v := domain.MustParseVersion("1.1.0")
	noVolumes := ports.BackupManifest{ID: "b4", Components: []ports.ComponentRecord{
		{Component: ports.ComponentDatabase}, {Component: ports.ComponentConfig},
	}}
	for _, selected := range [][]ports.Component{
		{ports.ComponentVolumes}, {ports.ComponentConfig}, {ports.ComponentVolumes, ports.ComponentManifest},
	} {
		err := noVolumes.CheckRestoreHook(selected, v, false)
		if err == nil || !strings.Contains(err.Error(),
			"backup b4 holds no volumes, and release 1.1.0 declares no restore operation to put back the rest") {
			t.Errorf("%v out of a backup with no volumes, under a release with no hook: %v", selected, err)
		} else if strings.Contains(domain.AsError(err).Hint, "--component volumes") {
			t.Errorf("%v: the remedy names a restore of volumes the backup does not hold: %q",
				selected, domain.AsError(err).Hint)
		}
		if err := noVolumes.CheckRestoreHook(selected, v, true); err != nil {
			t.Errorf("%v was refused under a release that declares the hook: %v", selected, err)
		}
	}
	// The database selected is still refused as the database, by name, and
	// without the volumes for a remedy.
	err := noVolumes.CheckRestoreHook(nil, v, false)
	if err == nil || !strings.Contains(err.Error(), "holds the database component, ") ||
		strings.Contains(domain.AsError(err).Hint, "--component volumes") {
		t.Errorf("a database with no hook and no volumes: %v", err)
	}
}

// A restore needs a restore hook when it puts back a database or files the
// backup holds, and only then: a backup of volumes alone, a selection that
// leaves both out, or a release that declares the hook all pass.
func TestARestoreNeedsAHookOnlyForTheDatabaseAndFiles(t *testing.T) {
	v := domain.MustParseVersion("1.1.0")
	database := ports.BackupManifest{ID: "b1", Components: []ports.ComponentRecord{
		{Component: ports.ComponentDatabase}, {Component: ports.ComponentVolumes},
	}}
	files := ports.BackupManifest{ID: "b2", Components: []ports.ComponentRecord{
		{Component: ports.ComponentFiles}, {Component: ports.ComponentFiles},
	}}
	volumes := ports.BackupManifest{ID: "b3", Components: []ports.ComponentRecord{
		{Component: ports.ComponentVolumes}, {Component: ports.ComponentConfig},
	}}

	err := database.CheckRestoreHook(nil, v, false)
	if err == nil || !strings.Contains(err.Error(), "backup b1 holds the database component, ") ||
		!strings.Contains(err.Error(), "release 1.1.0 declares no restore operation") {
		t.Errorf("a database with no hook to restore it: %v", err)
	}
	err = files.CheckRestoreHook([]ports.Component{ports.ComponentFiles}, v, false)
	if err == nil || !strings.Contains(err.Error(), "holds the files component, ") {
		t.Errorf("files with no hook to restore them, named once: %v", err)
	}
	// The database asked for, and only files held: refused all the same. A
	// backup taken before a `database` artifact was filed as the database
	// holds its dump as files, and the hook is handed every artifact
	// whatever its label, so the label cannot say the dump is not there.
	err = files.CheckRestoreHook([]ports.Component{ports.ComponentVolumes, ports.ComponentDatabase}, v, false)
	if err == nil || !strings.Contains(err.Error(), "holds the files component, ") {
		t.Errorf("a database asked for out of a backup whose dump may be filed as files: %v", err)
	}
	// A restore hook over a backup a narrowed backup hook wrote nothing into
	// is refused, unless the volumes alone are asked for.
	err = volumes.CheckHookCapture(nil, true, true)
	if err == nil || !strings.Contains(err.Error(), "backup b3 holds no database or files") {
		t.Errorf("a restore hook over a backup its hook never wrote: %v", err)
	}
	for name, err := range map[string]error{
		"capture, volumes selected":  volumes.CheckHookCapture([]ports.Component{ports.ComponentVolumes}, true, true),
		"capture, no restore hook":   volumes.CheckHookCapture(nil, false, true),
		"capture, hook not narrowed": volumes.CheckHookCapture(nil, true, false),
		"capture, a database held":   database.CheckHookCapture(nil, true, true),
		"capture, files held":        files.CheckHookCapture(nil, true, true),
		"the hook declared":          database.CheckRestoreHook(nil, v, true),
		"volumes selected":           database.CheckRestoreHook([]ports.Component{ports.ComponentVolumes}, v, false),
		"a backup of volumes":        volumes.CheckRestoreHook(nil, v, false),
	} {
		if err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
}

// A restore of the selected components that puts back nothing of the backup is
// refused, naming what it holds and the `--component` that puts it back: the
// volumes out of a backup with none, or only what no restore puts back (#860).
// The hook is handed every artifact, so the database selected puts back files.
func TestARestoreThatPutsBackNothingIsRefused(t *testing.T) {
	v := domain.MustParseVersion("1.1.0")
	database := ports.BackupManifest{ID: "b5", Components: []ports.ComponentRecord{
		{Component: ports.ComponentDatabase}, {Component: ports.ComponentConfig},
	}}
	everything := ports.BackupManifest{ID: "b6", Components: []ports.ComponentRecord{
		{Component: ports.ComponentConfig}, {Component: ports.ComponentFiles},
		{Component: ports.ComponentDatabase}, {Component: ports.ComponentVolumes},
	}}
	nothing := ports.BackupManifest{ID: "b7", Components: []ports.ComponentRecord{
		{Component: ports.ComponentConfig}, {Component: ports.ComponentExport},
	}}
	for name, tc := range map[string]struct {
		err           error
		message, hint string
	}{
		"the volumes, out of a backup with none": {
			database.CheckRestoresSomething([]ports.Component{ports.ComponentVolumes}, v, true),
			"backup b5 holds the database, and `--component volumes` puts back none of it under release 1.1.0",
			"`--component database` puts back the database",
		},
		"the config, under a release with the operation": {
			everything.CheckRestoresSomething([]ports.Component{ports.ComponentConfig, ports.ComponentManifest}, v, true),
			"backup b6 holds the volumes, the database and the files, and `--component config,manifest` puts back none",
			"`--component volumes,database,files` puts back the volumes, the database and the files",
		},
		"the config, under a release without it": {
			everything.CheckRestoresSomething([]ports.Component{ports.ComponentConfig}, v, false),
			"backup b6 holds the volumes, the database and the files, and `--component config` puts back none",
			"`--component volumes` puts back the volumes, and only a release that declares a `restore` " +
				"operation puts back the database and the files",
		},
		"everything, out of a backup of none of the product's data": {
			nothing.CheckRestoresSomething(nil, v, true),
			"backup b7 holds none of the product's data, and a restore of everything puts back none of it",
			"",
		},
	} {
		refusal := domain.AsError(tc.err)
		switch {
		case tc.err == nil:
			t.Errorf("%s was not refused", name)
		case domain.ExitCode(tc.err) != domain.ExitBackup:
			t.Errorf("%s: refused with exit %d, not as a backup error", name, domain.ExitCode(tc.err))
		case !strings.Contains(refusal.Message, tc.message):
			t.Errorf("%s: %q does not say %q", name, refusal.Message, tc.message)
		case refusal.Hint != tc.hint && (tc.hint == "" || !strings.Contains(refusal.Hint, tc.hint)):
			t.Errorf("%s: hint %q, want %q", name, refusal.Hint, tc.hint)
		}
	}
	files := ports.BackupManifest{ID: "b8", Components: []ports.ComponentRecord{{Component: ports.ComponentFiles}}}
	for name, err := range map[string]error{
		"everything":                       everything.CheckRestoresSomething(nil, v, false),
		"the volumes":                      everything.CheckRestoresSomething([]ports.Component{ports.ComponentVolumes}, v, false),
		"the volumes and the config":       everything.CheckRestoresSomething([]ports.Component{ports.ComponentConfig, ports.ComponentVolumes}, v, false),
		"the database":                     database.CheckRestoresSomething([]ports.Component{ports.ComponentDatabase}, v, true),
		"the database, filed as the files": files.CheckRestoresSomething([]ports.Component{ports.ComponentDatabase}, v, true),
		"the files, filed as the database": database.CheckRestoresSomething([]ports.Component{ports.ComponentFiles}, v, true),
	} {
		if err != nil {
			t.Errorf("a restore of %s, which puts something back, was refused: %v", name, err)
		}
	}
}
