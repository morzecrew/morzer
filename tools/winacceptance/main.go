//go:build windows

// Command winacceptance is the acceptance run on Windows 11 (RFC 0074
// decision 134, RFC 0079 decision 114): the record a release needs before it
// ships its Windows archive. `just windows-acceptance-build <version>` builds
// it beside a morzer.exe of that version. Both are copied to one folder on a
// Windows 11 that holds no morzer, with the sops.exe the installation guide
// fetches, and run there from an elevated prompt:
//
//	acceptance.exe                   the first phase, then restart Windows
//	acceptance.exe --after-reboot    the second, which writes the record
//	acceptance.exe --clean           takes away what a failed run left
//
// It installs into the machine's own tree, as an operator does, so it refuses
// a machine that has one already. The release it installs runs this program as
// each service, by its first argument.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/morzecrew/morzer/internal/domain"
)

// Stamped by `just windows-acceptance-build`.
var version, commit string

const (
	product = "mzaccept"
	prefix  = "Morzer." + product + "."
	group   = "Morzer." + product
	marked  = " (stopped by morzer)"
	passed  = "the acceptance run passed"
	owner   = "the morzer on this machine was installed by acceptance.exe, for the installation " + product + "\n"
)

// The services of the release: app starts at boot by SCM's own hand, worker
// after it by the manager's start at boot, and extra is the one held by hand.
var services = []string{"app", "worker", "extra"}

func main() {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	switch arg {
	case "serve":
		serve()
	case "task":
		fmt.Println("hello from the task")
	case "", "--after-reboot", "--clean":
		os.Exit(start(arg))
	default:
		fmt.Fprintln(os.Stderr, "usage: acceptance.exe [--after-reboot | --clean]")
		os.Exit(2)
	}
}

// serve runs until the runner's Ctrl+Break, which Go delivers as an interrupt.
func serve() {
	fmt.Printf("serving as %s\n", strings.Join(os.Args[2:], " "))
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop
}

type run struct {
	out    io.Writer
	record bytes.Buffer
	svcs   *mgr.Mgr
	morzer string // the installed manager
	here   string // the folder this program and the morzer.exe beside it are in
	work   string // the bundles and the first phase's output
	tree   string // the machine's tree
	bin    string // where the manager is installed
}

func start(arg string) int {
	if version == "" || commit == "" {
		fmt.Fprintln(os.Stderr, "this build carries no version: build it with just windows-acceptance-build <version>")
		return 1
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		fmt.Fprintln(os.Stderr, "run this from an elevated prompt: it registers services")
		return 1
	}
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	m, err := mgr.Connect()
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect to the Service Control Manager:", err)
		return 1
	}
	defer func() { _ = m.Disconnect() }()
	r := &run{
		svcs: m,
		here: filepath.Dir(self),
		work: filepath.Join(os.Getenv("ProgramData"), "morzer-acceptance"),
		tree: filepath.Join(os.Getenv("ProgramData"), "morzer"),
		bin:  filepath.Join(os.Getenv("ProgramFiles"), "morzer"),
	}
	r.morzer = filepath.Join(r.bin, "morzer.exe")
	r.out = io.MultiWriter(os.Stdout, &r.record)
	switch arg {
	case "--clean":
		if err := r.clean(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	case "--after-reboot":
		err = r.second()
	default:
		err = r.first()
	}
	if err != nil {
		fmt.Fprintf(r.out, "\nFAILED: %v\n", err)
		fmt.Fprintln(os.Stderr, "run acceptance.exe --clean to take away what this run left")
		return 1
	}
	return 0
}

// first runs everything before the restart, and keeps its output for the
// second phase.
func (r *run) first() error {
	fmt.Fprintf(r.out, "morzer %s, the acceptance run on Windows\ncommit %s\n%s\n", version, commit, windowsVersion())
	r.step("checking the machine")
	for _, dir := range []string{r.tree, r.bin, r.work} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s is already there: run this on a Windows 11 that holds no morzer", dir)
		}
	}
	names, err := r.svcs.ListServices()
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, "Morzer.") {
			return fmt.Errorf("service %s is already registered: run this on a Windows 11 that holds no morzer", name)
		}
	}
	r.info("no morzer on this machine")
	// The run's own mark says the machine's morzer is this run's: --clean
	// takes away nothing on a machine that does not have it.
	if err := writeFile(r.ownerFile(), []byte(owner)); err != nil {
		return err
	}

	r.step("installing the manager, and sops beside it")
	for _, name := range []string{"morzer.exe", "sops.exe"} {
		data, err := os.ReadFile(filepath.Join(r.here, name))
		if err != nil {
			return fmt.Errorf("the %s this run installs goes beside acceptance.exe: %w", name, err)
		}
		if err := writeFile(filepath.Join(r.bin, name), data); err != nil {
			return err
		}
	}
	if err := r.command(filepath.Join(r.bin, "sops.exe"), "--version", "--disable-version-check"); err != nil {
		return err
	}
	if _, err := r.manager("version"); err != nil {
		return err
	}
	if err := r.sameBuild(); err != nil {
		return err
	}

	r.step("the releases: 1.0.0, and 1.1.0 changing worker alone")
	self, err := os.ReadFile(filepath.Join(r.here, "acceptance.exe"))
	if err != nil {
		return err
	}
	for _, v := range []string{"1.0.0", "1.1.0"} {
		if err := r.bundle(v, self); err != nil {
			return err
		}
		if _, err := r.manager("release", "verify", r.bundlePath(v)); err != nil {
			return err
		}
	}

	r.step("init and apply")
	if _, err := r.manager("init", "--release", r.bundlePath("1.0.0"), "--no-recovery-recipient"); err != nil {
		return err
	}
	if _, err := r.manager("apply"); err != nil {
		return err
	}
	if err := r.expect("after apply", running("app", "worker", "extra")); err != nil {
		return err
	}

	r.step("status")
	if err := r.status("1.0.0"); err != nil {
		return err
	}

	r.step("a task, as a service of its own")
	out, err := r.manager("task", "run", "hello", "--output")
	if err != nil {
		return err
	}
	if !strings.Contains(out, "hello from the task") {
		return errors.New("the task's output is not in what task run printed")
	}
	if u := r.query("worker.run"); u.exists {
		return errors.New("the task's service is still registered after it ended")
	}
	r.info("the task printed its line, and its service is gone")

	r.step("an update restarts only what changed")
	before, err := r.pids()
	if err != nil {
		return err
	}
	if _, err := r.manager("update", r.bundlePath("1.1.0")); err != nil {
		return err
	}
	if err := r.restarted(before, "after the update", "worker"); err != nil {
		return err
	}
	if err := r.status("1.1.0"); err != nil {
		return err
	}

	r.step("rollback")
	before, err = r.pids()
	if err != nil {
		return err
	}
	if _, err := r.manager("rollback"); err != nil {
		return err
	}
	if err := r.restarted(before, "after the rollback", "worker"); err != nil {
		return err
	}
	if err := r.status("1.0.0"); err != nil {
		return err
	}

	r.step("doctor")
	out, err = r.manager("doctor")
	if err != nil {
		return err
	}
	// Its probe round-trips a document through sops, which has no
	// /dev/stdin to read here.
	if strings.Contains(out, "sops did not") {
		return errors.New("doctor's probe could not encrypt or decrypt through sops")
	}

	r.step("stop disables and marks each service; start takes both away")
	if _, err := r.manager("stop"); err != nil {
		return err
	}
	if err := r.expect("after stop", stoppedBy(true, "app", "worker", "extra")); err != nil {
		return err
	}
	if _, err := r.manager("start"); err != nil {
		return err
	}
	if err := r.expect("after start", running("app", "worker", "extra")); err != nil {
		return err
	}

	r.step("a service disabled by hand stays held through stop and start")
	if err := r.command("sc.exe", "config", prefix+"extra", "start=", "disabled"); err != nil {
		return err
	}
	if _, err := r.manager("stop"); err != nil {
		return err
	}
	if _, err := r.manager("start"); err != nil {
		return err
	}
	if err := r.expect("after start", running("app", "worker"), stoppedBy(false, "extra")); err != nil {
		return err
	}

	if err := writeFile(r.phaseOne(), r.record.Bytes()); err != nil {
		return err
	}
	if err := writeFile(r.phaseOneEnded(), []byte(time.Now().UTC().Format(time.RFC3339Nano))); err != nil {
		return err
	}
	r.step("the first phase passed")
	r.info("restart Windows, log in, then run: acceptance.exe --after-reboot")
	return nil
}

// second checks what the restart brought back, removes the installation,
// checks nothing of it is left, and writes the record.
func (r *run) second() error {
	phase1, err := os.ReadFile(r.phaseOne())
	if err != nil {
		return fmt.Errorf("no first phase: run acceptance.exe first: %w", err)
	}
	if want := fmt.Sprintf("morzer %s, the acceptance run on Windows\ncommit %s\n", version, commit); !bytes.HasPrefix(phase1, []byte(want)) {
		return errors.New("the first phase was run by another build of this program")
	}
	// The record holds the first phase's output, then this one's; this one's
	// goes to the terminal alone.
	r.record.Reset()
	r.record.Write(phase1)
	fmt.Fprintln(r.out, "\n== after the restart ==")

	r.step("Windows restarted since the first phase")
	ended, err := os.ReadFile(r.phaseOneEnded())
	if err != nil {
		return err
	}
	end, err := time.Parse(time.RFC3339Nano, string(ended))
	if err != nil {
		return err
	}
	booted := time.Now().UTC().Add(-upTime())
	if !booted.After(end) {
		return fmt.Errorf("the last start of Windows, at %s, was before the first phase ended at %s: restart it, then run this again",
			booted.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	r.info("Windows started at %s, after the first phase ended at %s", booted.Format(time.RFC3339), end.Format(time.RFC3339))

	r.step("the restart brought back what was running, and kept the hold")
	if err := r.expect("after the restart", running("app", "worker"), stoppedBy(false, "extra")); err != nil {
		return err
	}
	// SCM starts app at boot, which depends on nothing; worker depends on
	// it, so only the start at boot can have started it.
	if u := r.query("app"); u.start != mgr.StartAutomatic {
		return errors.New("app does not start automatically: SCM did not start it at boot")
	}
	if u := r.query("worker"); u.start != mgr.StartManual {
		return errors.New("worker does not start on demand: something other than the start at boot may have started it")
	}
	r.info("SCM started app, and the start at boot started worker, which depends on it")

	r.step("doctor warns for the held service")
	out, err := r.manager("doctor")
	if err != nil {
		return err
	}
	// scm.held, which the operator's doctor names by what it checks.
	if !strings.Contains(out, "service extra is disabled") {
		return errors.New("doctor does not warn that extra is held")
	}

	r.step("installation remove")
	id, err := r.installationID()
	if err != nil {
		return err
	}
	if _, err := r.manager("installation", "remove", "--purge", "--force", "--confirm", id); err != nil {
		return err
	}
	if left := r.leftovers(); len(left) > 0 {
		return fmt.Errorf("installation remove left %s", strings.Join(left, "; "))
	}
	r.info("no service, group, scheduled task or folder of it is left, but the removal's own record")

	fmt.Fprintf(r.out, "\n%s\n", passed)
	result := bytes.Clone(r.record.Bytes())
	if err := r.clean(); err != nil {
		return err
	}
	record := filepath.Join(r.here, "acceptance-v"+version+".txt")
	if err := os.WriteFile(record, result, 0o644); err != nil { //nolint:gosec // a record for the operator to read
		return err
	}
	fmt.Printf("\nrecorded %s: copy it to the checkout and run just windows-acceptance-record %s <that file>\n", record, version)
	return nil
}

func (r *run) phaseOne() string { return filepath.Join(r.work, "phase1.txt") }

// upTime is how long ago Windows started: GetTickCount64, which counts from
// boot and starts again at each restart. The build is amd64, where the call
// returns the 64-bit count whole.
func upTime() time.Duration {
	ms, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount64").Call()
	return time.Duration(ms) * time.Millisecond
}

func (r *run) phaseOneEnded() string { return filepath.Join(r.work, "phase1-ended.txt") }

func (r *run) ownerFile() string { return filepath.Join(r.work, "owner.txt") }

// sameBuild checks the installed manager is the version and commit this
// program was built at, which the record names.
func (r *run) sameBuild() error {
	out, err := exec.Command(r.morzer, "--json", "version").Output() //nolint:gosec // the manager this run installed
	if err != nil {
		return fmt.Errorf("morzer --json version: %w", err)
	}
	var doc struct {
		Data struct {
			Version string `json:"version"`
			Commit  string `json:"commit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return fmt.Errorf("morzer --json version: %w", err)
	}
	if doc.Data.Version != version || doc.Data.Commit != commit {
		return fmt.Errorf("the morzer.exe beside this program is %s at %s, not %s at %s: build both with just windows-acceptance-build",
			doc.Data.Version, doc.Data.Commit, version, commit)
	}
	r.info("morzer %s at %s, as this program", version, commit)
	return nil
}

func (r *run) bundlePath(v string) string { return filepath.Join(r.work, "bundle-"+v) }

// bundle writes release v: three services running this program, a task, and a
// secret with an owner, as a release that also runs on Linux declares one.
// 1.1.0 gives worker another argument, so its definition alone changes.
func (r *run) bundle(v string, program []byte) error {
	dir := r.bundlePath(v)
	workerArgs := "[serve, worker]"
	if v == "1.1.0" {
		workerArgs = "[serve, worker, again]"
	}
	manifest := fmt.Sprintf(`api_version: selfhost/v1alpha1
kind: application-release
metadata:
  name: %s
  version: %s
  description: Three services the Service Control Manager runs, for the acceptance run
  vendor: example
runtimes:
  scm:
    files: [windows/services.yaml]
requirements:
  platforms: [windows]
  architectures: [amd64]
images:
  unused: registry.example/%s/unused@sha256:0000000000000000000000000000000000000000000000000000000000000001
backup:
  data: none
secrets:
  schema: secrets.schema.yaml
tasks:
  hello:
    description: Print a line
    service: worker
    command: [task]
compatibility:
  database: none
  rollback_safe: true
  min_manager_version: "%s"
`, product, v, product, domain.WindowsMinManagerVersion)
	services := fmt.Sprintf(`services:
  app:
    program: {release: bin/acceptance.exe}
    args: [serve, app]
  worker:
    program: {release: bin/acceptance.exe}
    args: %s
    depends_on: [app]
  extra:
    program: {release: bin/acceptance.exe}
    args: [serve, extra]
`, workerArgs)
	// An owner is Linux's: Windows renders the secret and enforces none.
	// worker reads it, not app, since SCM starts no service at boot that
	// reads a secret (RFC 0074 decision 20).
	const secrets = `api_version: selfhost/v1alpha1
secrets:
  - name: token
    description: Read by worker
    required: true
    generator: {kind: hex, length: 32}
    services: [worker]
    owner: "65532:65532"
`
	for name, data := range map[string][]byte{
		"manifest.yaml":         []byte(manifest),
		"secrets.schema.yaml":   []byte(secrets),
		"windows/services.yaml": []byte(services),
		"bin/acceptance.exe":    program,
	} {
		if err := writeFile(filepath.Join(dir, name), data); err != nil {
			return err
		}
	}
	r.info("%s in %s", v, dir)
	return nil
}

func (r *run) step(title string) { fmt.Fprintf(r.out, "\n== %s ==\n", title) }

func (r *run) info(format string, args ...any) { fmt.Fprintf(r.out, "   "+format+"\n", args...) }

// manager runs the installed morzer.exe, its output into the record.
func (r *run) manager(args ...string) (string, error) {
	fmt.Fprintf(r.out, "> morzer %s\n", strings.Join(args, " "))
	out, err := exec.Command(r.morzer, args...).CombinedOutput() //nolint:gosec // the manager this run installed
	_, _ = r.out.Write(out)
	if err != nil {
		return string(out), fmt.Errorf("morzer %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// command runs an operator's tool, its output into the record.
func (r *run) command(name string, args ...string) error {
	fmt.Fprintf(r.out, "> %s %s\n", name, strings.Join(args, " "))
	out, err := exec.Command(name, args...).CombinedOutput() //nolint:gosec // a tool of Windows' own
	_, _ = r.out.Write(out)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// statusDoc is what this run reads of `morzer --json status`.
type statusDoc struct {
	Data struct {
		InstallationID string `json:"installation_id"`
		Release        struct {
			Version string `json:"version"`
		} `json:"current_release"`
	} `json:"data"`
}

func (r *run) statusJSON() (statusDoc, error) {
	var doc statusDoc
	out, err := exec.Command(r.morzer, "--json", "status").Output() //nolint:gosec // the manager this run installed
	if err != nil {
		return doc, fmt.Errorf("morzer --json status: %w", err)
	}
	return doc, json.Unmarshal(out, &doc)
}

// status prints the operator's status and checks the version the JSON one
// names.
func (r *run) status(want string) error {
	if _, err := r.manager("status"); err != nil {
		return err
	}
	doc, err := r.statusJSON()
	if err != nil {
		return err
	}
	if doc.Data.Release.Version != want {
		return fmt.Errorf("status names release %q, not %s", doc.Data.Release.Version, want)
	}
	return nil
}

func (r *run) installationID() (string, error) {
	doc, err := r.statusJSON()
	if err != nil {
		return "", err
	}
	if doc.Data.InstallationID == "" {
		return "", errors.New("status names no installation id")
	}
	return doc.Data.InstallationID, nil
}

// unit is what SCM says of one of the release's services.
type unit struct {
	exists  bool
	state   svc.State
	pid     uint32
	start   uint32
	display string
}

func (r *run) query(service string) unit {
	s, err := r.svcs.OpenService(prefix + service)
	if err != nil {
		return unit{}
	}
	defer func() { _ = s.Close() }()
	u := unit{exists: true}
	if st, err := s.Query(); err == nil {
		u.state, u.pid = st.State, st.ProcessId
	}
	if c, err := s.Config(); err == nil {
		u.start, u.display = c.StartType, c.DisplayName
	}
	return u
}

// A want is what a service should be, or why it is not.
type want func(r *run) error

// running wants each service running, not disabled, and named as registered.
func running(names ...string) want {
	return func(r *run) error {
		for _, name := range names {
			u := r.query(name)
			switch {
			case !u.exists:
				return fmt.Errorf("%s is not registered", name)
			case u.state != svc.Running:
				return fmt.Errorf("%s is not running", name)
			case u.start == mgr.StartDisabled:
				return fmt.Errorf("%s is running but disabled", name)
			case u.display != prefix+name:
				return fmt.Errorf("%s is named %q in Services", name, u.display)
			}
		}
		return nil
	}
}

// stoppedBy wants each service stopped and disabled, with morzer's mark when
// morzer's stop disabled it, and without when an operator did.
func stoppedBy(morzer bool, names ...string) want {
	return func(r *run) error {
		for _, name := range names {
			u := r.query(name)
			display := prefix + name
			if morzer {
				display += marked
			}
			switch {
			case !u.exists:
				return fmt.Errorf("%s is not registered", name)
			case u.state != svc.Stopped:
				return fmt.Errorf("%s is not stopped", name)
			case u.start != mgr.StartDisabled:
				return fmt.Errorf("%s is not disabled", name)
			case u.display != display:
				return fmt.Errorf("%s is named %q in Services, not %q", name, u.display, display)
			}
		}
		return nil
	}
}

// expect waits up to two minutes for every want, as a start at boot takes a
// while after the login.
func (r *run) expect(when string, wants ...want) error {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		var err error
		for _, w := range wants {
			if err = w(r); err != nil {
				break
			}
		}
		if err == nil {
			r.report()
			return nil
		}
		if time.Now().After(deadline) {
			r.report()
			return fmt.Errorf("%s: %w", when, err)
		}
		time.Sleep(time.Second)
	}
}

// report prints what SCM says of each service.
func (r *run) report() {
	for _, name := range services {
		u := r.query(name)
		if !u.exists {
			r.info("%-7s not registered", name)
			continue
		}
		r.info("%-7s %-8s pid %-6d %-9s %q", name, states[u.state], u.pid, starts[u.start], u.display)
	}
}

var states = map[svc.State]string{
	svc.Stopped: "stopped", svc.StartPending: "starting", svc.StopPending: "stopping",
	svc.Running: "running", svc.ContinuePending: "resuming", svc.PausePending: "pausing", svc.Paused: "paused",
}

var starts = map[uint32]string{
	mgr.StartAutomatic: "automatic", mgr.StartManual: "manual", mgr.StartDisabled: "disabled",
}

func (r *run) pids() (map[string]uint32, error) {
	out := map[string]uint32{}
	for _, name := range services {
		u := r.query(name)
		if u.state != svc.Running || u.pid == 0 {
			return nil, fmt.Errorf("%s is not running", name)
		}
		out[name] = u.pid
	}
	return out, nil
}

// restarted checks that changed alone runs under another process, and every
// other service under the one it had.
func (r *run) restarted(before map[string]uint32, when, changed string) error {
	if err := r.expect(when, running(services...)); err != nil {
		return err
	}
	after, err := r.pids()
	if err != nil {
		return err
	}
	for _, name := range services {
		if moved := after[name] != before[name]; moved != (name == changed) {
			return fmt.Errorf("%s: %s ran as %d before and %d after", when, name, before[name], after[name])
		}
	}
	r.info("%s alone restarted", changed)
	return nil
}

// leftovers is what an installation remove should have taken away and did
// not.
func (r *run) leftovers() []string {
	left := r.registered()
	for _, dir := range []string{"opt", "run", "etc"} {
		path := filepath.Join(r.tree, dir, product)
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			left = append(left, path)
		}
	}
	return append(left, r.kept()...)
}

// registered is what Windows still holds of the installation: a service, its
// group, a scheduled task.
func (r *run) registered() []string {
	var left []string
	names, err := r.svcs.ListServices()
	if err != nil {
		return []string{"the services could not be listed: " + err.Error()}
	}
	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			left = append(left, "service "+name)
		}
	}
	if exec.Command("net", "localgroup", group).Run() == nil { //nolint:gosec // a constant name
		left = append(left, "group "+group)
	}
	if out, err := exec.Command("schtasks", "/query", "/fo", "csv", "/nh").Output(); err == nil &&
		strings.Contains(strings.ToLower(string(out)), strings.ToLower(`\Morzer\`+product+`\`)) {
		left = append(left, `scheduled tasks under \Morzer\`+product)
	}
	return left
}

// kept is what a purge left under var\lib\<installation> beyond the record it
// keeps of itself and names: the removal's journal,
// manager\operations-removed-<op>.jsonl.zst, and its attestation,
// attestations\<op>.*. And the locks the removal held while it ran, which
// stay as empty files under manager\locks. No other folder may stay, empty
// or not.
func (r *run) kept() []string {
	state := filepath.Join(r.tree, "var", "lib", product)
	journals, _ := filepath.Glob(filepath.Join(state, "manager", "operations-removed-*.jsonl.zst"))
	if len(journals) != 1 {
		return []string{fmt.Sprintf("%d journals of the removal under %s, where a purge keeps one", len(journals), state)}
	}
	op := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(journals[0]), "operations-removed-"), ".jsonl.zst")
	var left []string
	_ = filepath.WalkDir(state, func(path string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			left = append(left, path+": "+err.Error())
		case e.IsDir():
			if rel, _ := filepath.Rel(state, path); !slices.Contains([]string{".", "attestations", "manager", filepath.Join("manager", "locks")}, rel) {
				left = append(left, path)
				return fs.SkipDir
			}
		case path == journals[0]:
		case filepath.Base(filepath.Dir(path)) == "attestations" && strings.HasPrefix(e.Name(), op+"."):
		case filepath.Base(filepath.Dir(path)) == "locks" && empty(e):
		default:
			left = append(left, path)
		}
		return nil
	})
	return left
}

func empty(e fs.DirEntry) bool {
	info, err := e.Info()
	return err == nil && info.Size() == 0
}

// others is every installation in the machine tree but this run's.
func (r *run) others() []string {
	var out []string
	for _, dir := range []string{"etc", "opt", "run", filepath.Join("var", "lib")} {
		entries, _ := os.ReadDir(filepath.Join(r.tree, dir))
		for _, e := range entries {
			if e.IsDir() && e.Name() != product {
				out = append(out, filepath.Join(r.tree, dir, e.Name()))
			}
		}
	}
	return out
}

// clean takes away what a run left: the installation, whatever of it a
// failed removal kept, the manager it installed and its own folder. The run
// refused a machine that had any of them, and marked the machine its own
// before it made anything: without that mark, or with another installation in
// the tree, clean takes nothing. The mark goes last, once nothing else is
// left, so a clean that fails can be run again.
func (r *run) clean() error {
	if mark, err := os.ReadFile(r.ownerFile()); err != nil || string(mark) != owner {
		return fmt.Errorf("%s does not say this machine's morzer is an acceptance run's: clean takes nothing away", r.ownerFile())
	}
	if others := r.others(); len(others) > 0 {
		return fmt.Errorf("%s also holds %s, which this run did not make: clean takes nothing away",
			r.tree, strings.Join(others, ", "))
	}
	if id, err := r.installationID(); err == nil {
		_, _ = r.manager("installation", "remove", "--purge", "--force", "--confirm", id)
	}
	if names, err := r.svcs.ListServices(); err == nil {
		for _, name := range names {
			if strings.HasPrefix(name, prefix) {
				_ = r.command("sc.exe", "stop", name)
				_ = r.command("sc.exe", "delete", name)
			}
		}
	}
	_ = exec.Command("net", "localgroup", group, "/delete").Run()                       //nolint:gosec // a constant name
	_ = exec.Command("schtasks", "/delete", "/f", "/tn", `\Morzer\`+product+`\*`).Run() //nolint:gosec // a constant name
	left := r.registered()
	for _, dir := range []string{r.tree, r.bin} {
		if err := os.RemoveAll(dir); err != nil {
			left = append(left, err.Error())
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("clean left %s; %s stays, so acceptance.exe --clean can try again",
			strings.Join(left, "; "), r.ownerFile())
	}
	return os.RemoveAll(r.work)
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644) //nolint:gosec // the run's own files
}

// windowsVersion names the edition and build, as winver does.
func windowsVersion() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "Windows, version unknown: " + err.Error()
	}
	defer func() { _ = k.Close() }()
	product, _, _ := k.GetStringValue("ProductName")
	display, _, _ := k.GetStringValue("DisplayVersion")
	build, _, _ := k.GetStringValue("CurrentBuild")
	ubr, _, _ := k.GetIntegerValue("UBR")
	major, minor, _ := windows.RtlGetNtVersionNumbers()
	// Windows 11 keeps Windows 10's ProductName; its builds start at 22000.
	if b, err := strconv.Atoi(build); err == nil && b >= 22000 {
		product = strings.Replace(product, "Windows 10", "Windows 11", 1)
	}
	return fmt.Sprintf("%s %s, build %s.%d (NT %d.%d)", product, display, build, ubr, major, minor)
}
