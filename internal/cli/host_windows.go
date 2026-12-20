package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/morzecrew/morzer/internal/adapters/bitlocker"
	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	scmruntime "github.com/morzecrew/morzer/internal/adapters/runtime/scm"
	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/adapters/supervisor/tasksched"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// A Windows host as RFC 0079's P1 builds it: no container engine of its own
// to settle, no container runtime (decision 15), no user layout, and a
// service supervisor that refuses every change until P4 builds it.

func engineRunner(runner exec.Runner, _ domain.Paths) (
	exec.Runner, func(context.Context) (ports.EngineCLI, error), func(context.Context, bool) error,
) {
	searchAsSystemDoes()
	return runner, nil, nil
}

// searchAsSystemDoes sets the PATH this process searches, and passes to what
// it starts, to what a task running as SYSTEM searches: the directory
// morzer.exe runs from, then the machine's PATH. The sops.exe beside morzer.exe
// is found whoever runs the command (RFC 0079 decision 24), and one only on an
// administrator's own PATH is found by no command, doctor included, as it is
// not at boot (§9). Only SYSTEM and Administrators may write that directory:
// manager.binary walks it. Where the machine's PATH cannot be read, the
// process's own follows the directory. The current directory, which Windows
// searches before PATH, is searched by neither: a sops.exe in the folder a
// command is typed in would come before the one beside morzer.exe, and Go
// refuses it as not found.
func searchAsSystemDoes() {
	_ = os.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
	exe, err := os.Executable()
	if err != nil {
		return
	}
	machine, read := machinePath()
	_ = os.Setenv("PATH", systemPath(filepath.Dir(exe), machine, read, os.Getenv("PATH")))
}

// systemPath is dir, then the machine's PATH, or the process's own where the
// machine's could not be read. A machine PATH read and left empty, every entry
// naming a per-user variable say, stays empty: dir alone.
func systemPath(dir, machine string, read bool, process string) string {
	if !read {
		machine = process
	}
	entries := []string{dir}
	for _, e := range filepath.SplitList(machine) {
		if e != "" && !strings.EqualFold(e, dir) {
			entries = append(entries, e)
		}
	}
	return joinPath(entries)
}

// joinPath joins PATH entries, quoting one that holds the separator, as
// Windows and filepath.SplitList read it back.
func joinPath(entries []string) string {
	quoted := make([]string, len(entries))
	for i, e := range entries {
		quoted[i] = e
		if strings.ContainsRune(e, os.PathListSeparator) {
			quoted[i] = `"` + e + `"`
		}
	}
	return strings.Join(quoted, string(os.PathListSeparator))
}

// machinePath is the machine's PATH as the registry holds it, expanded as
// SYSTEM would expand it, and false when it cannot be read.
func machinePath() (string, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, registry.QUERY_VALUE)
	if err != nil {
		return "", false
	}
	defer func() { _ = k.Close() }()
	raw, _, err := k.GetStringValue("Path")
	if err != nil {
		return "", false
	}
	values := map[string]string{}
	names, _ := k.ReadValueNames(0)
	for _, name := range names {
		if v, _, err := k.GetStringValue(name); err == nil {
			values[name] = v
		}
	}
	folders := map[string]string{}
	for _, name := range machineFolders {
		if v := os.Getenv(name); v != "" {
			folders[name] = v
		}
	}
	return expandForSystem(raw, machineVars(values, folders)), true
}

// machineVars resolves the machine's variables, as Windows does at boot: the
// folders first, then each registry value once every variable it names is
// resolved, %TOOL_HOME% = %ProgramFiles%\Tool say. A value naming a per-user
// variable, or one in a loop, stays unresolved.
func machineVars(values, folders map[string]string) map[string]string {
	vars := map[string]string{}
	for name, v := range folders {
		vars[strings.ToUpper(name)] = v
	}
	pending := map[string]string{}
	for name, v := range values {
		if _, ok := vars[strings.ToUpper(name)]; !ok {
			pending[strings.ToUpper(name)] = v
		}
	}
	for progress := true; progress; {
		progress = false
		for name, v := range pending {
			if expanded, ok := expandKnown(v, vars); ok {
				vars[name] = expanded
				delete(pending, name)
				progress = true
			}
		}
	}
	return vars
}

// machineFolders are the variables Windows sets alike for every account,
// SYSTEM included.
var machineFolders = []string{"SystemRoot", "SystemDrive", "windir", "ProgramData", "ALLUSERSPROFILE", "PUBLIC",
	"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "CommonProgramFiles", "CommonProgramFiles(x86)", "CommonProgramW6432"}

// percentVar is a %NAME% reference in a registry value.
var percentVar = regexp.MustCompile(`%([^%;]+)%`)

// expandForSystem expands each entry of a PATH with vars alone. An entry that
// names any other variable, a per-user one such as %USERPROFILE% that SYSTEM
// would expand to its own profile, is left out rather than expanded as the
// user running the command.
func expandForSystem(raw string, vars map[string]string) string {
	var kept []string
	for _, entry := range filepath.SplitList(raw) {
		if expanded, ok := expandKnown(entry, vars); ok && expanded != "" {
			kept = append(kept, expanded)
		}
	}
	return joinPath(kept)
}

// expandKnown expands each %NAME% in s from vars, and is false when s names
// one vars does not hold.
func expandKnown(s string, vars map[string]string) (string, bool) {
	known := true
	expanded := percentVar.ReplaceAllStringFunc(s, func(ref string) string {
		v, ok := vars[strings.ToUpper(ref[1:len(ref)-1])]
		known = known && ok
		return v
	})
	return expanded, known
}

func ingestRelay(domain.Paths) compose.Option { return func(*compose.Runtime) {} }

var engineUser func() (uid, gid int, err error)

// diskEncryption reports whether BitLocker protects the volumes RunDir and the
// age identity are on, where decrypted secrets rest between boots (RFC 0079
// decisions 5 and 17), read by Windows PowerShell from System32, so PATH does
// not choose what runs.
//
// ponytail: a volume mounted in a folder reads as the drive the folder is on;
// GetVolumePathName and the volume's DeviceID would tell them apart.
func diskEncryption(runner exec.Runner, paths domain.Paths) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		var volumes []string
		for _, p := range []string{paths.RunDir, paths.AgeIdentityFile()} {
			abs, err := filepath.Abs(p)
			if err != nil {
				return false, err
			}
			v := strings.ToUpper(filepath.VolumeName(abs))
			if len(v) != 2 || v[1] != ':' {
				return false, fmt.Errorf("%s is on %s, which has no drive letter for BitLocker to report on", p, v)
			}
			// A folder on the way may be another volume's mount point, which
			// the drive letter does not name: refuse rather than vouch for
			// the volume that letter names.
			mount, err := volumeMount(abs)
			if err != nil {
				return false, fmt.Errorf("cannot tell which volume %s is on: %w", p, err)
			}
			if !strings.EqualFold(strings.TrimSuffix(mount, `\`), v) {
				return false, fmt.Errorf("%s is on the volume mounted at %s, which BitLocker is not asked about; "+
					"keep it on a volume with a drive letter", p, mount)
			}
			if !slices.Contains(volumes, v) {
				volumes = append(volumes, v)
			}
		}
		system, err := windows.GetSystemDirectory()
		if err != nil {
			return false, err
		}
		return bitlocker.On(ctx, runner, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), volumes)
	}
}

// volumeMount is the folder the volume holding path is mounted at, `C:\` say,
// read from path's nearest ancestor that exists.
func volumeMount(path string) (string, error) {
	for {
		_, err := os.Lstat(path)
		if err == nil {
			break
		}
		// Only past what is not there yet: a folder that cannot be read may
		// be another volume's mount point, and the drive above it is not.
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(name, &buf[0], uint32(len(buf))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

func runDirWriters(exec.Runner) func(context.Context, string) ([]string, error) { return nil }

func userTree() string { return "" }

func isUserTree(string) bool { return false }

func userPaths(product string) (domain.Paths, error) {
	return domain.Paths{}, domain.Internal(nil, "there is no user layout for %s on Windows", product)
}

// hostRuntimes is runtimes_linux.go's counterpart: Windows runs scm beside
// the incumbent, its services under the Service Control Manager (RFC 0074
// row 6).
func hostRuntimes(_ exec.Runner, _ func(exec.Line), redact []string, _ int,
	paths domain.Paths, health ports.HealthWaiter) []ports.Runtime {
	return []ports.Runtime{scmruntime.New(scmruntime.WithHost(paths, health), scmruntime.WithRedaction(redact))}
}

// newSupervisor writes the installation's tasks to Task Scheduler (RFC 0079
// §5.8), through the schtasks and Windows PowerShell in System32.
func newSupervisor(runner exec.Runner, paths domain.Paths) ports.Supervisor {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		system = `C:\Windows\System32`
	}
	opts := []tasksched.Option{tasksched.WithElevated(tokenElevated)}
	if !paths.SystemLayout() {
		opts = append(opts, tasksched.UnderRoot())
	}
	return tasksched.New(runner, paths, system, opts...)
}

func initrdNetwork(exec.Runner) func(context.Context) string { return nil }

// supervisedProducts is empty on Windows: the task store is readable by
// administrators only, and completion lists installations from <root>\etc.
func supervisedProducts(string, bool) []string { return nil }

// machineUnitDir and unitsWrittenForTree name nothing on Windows, where a tree
// under --root never had a task (RFC 0079 decision 104).
const machineUnitDir = ""

func unitsWrittenForTree(string, domain.Paths) string { return "" }

// terminalKeys are the signals the console's keys raise.
var terminalKeys = []os.Signal{os.Interrupt}

// detach starts a command in a process group of its own, so Ctrl+C at the
// console reaches the console and not the command, and on a console of its
// own with no window: one attached to the console's would be ended with it
// when its window closes. Whatever it starts shares that hidden console, so
// no window opens for it either.
func detach(cmd *osexec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}

// quietTerminal turns the console's echo off and returns what turns it back
// on: line input and Ctrl+C processing stay, as x/term.ReadPassword leaves
// them.
func quietTerminal(fd int) (restore func() error, err error) {
	h := windows.Handle(fd)
	var saved uint32
	if err := windows.GetConsoleMode(h, &saved); err != nil {
		return nil, domain.Internal(err, "cannot read the terminal state")
	}
	mode := saved&^windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_LINE_INPUT
	if err := windows.SetConsoleMode(h, mode); err != nil {
		return nil, domain.Internal(err, "cannot prepare the terminal")
	}
	return func() error { return windows.SetConsoleMode(h, saved) }, nil
}

// treeFree are the commands that never open the machine's tree, and run on
// Windows as anywhere (RFC 0079 row 31): of the release commands, only those
// that work on a bundle or a key the operator names. The others read or
// change the installed release store or its trust.
var treeFree = []string{
	"morzer version", "morzer help", "morzer completion", "morzer __complete",
	"morzer release new", "morzer release verify", "morzer release pack", "morzer release build",
	"morzer release sign", "morzer release archive", "morzer release push", "morzer release index",
	"morzer release key",
}

// guardMachineTree runs once, where a command first opens %ProgramData%\morzer
// (RFC 0079 decisions 2, 11, 31 and 32). The command needs an elevated or
// SYSTEM token; `init` makes the tree protected when it is absent, and no
// other command makes it; and a tree that anyone else can write is refused,
// never repaired in place. A tree under --root is the user's, and passes.
func guardMachineTree(command string, paths domain.Paths) error {
	if !paths.SystemLayout() || opensNoTree(command) {
		return nil
	}
	atomicfs.UseMachineRoot(paths.Root())
	return guardTree(command, paths.Root(), tokenElevated())
}

// opensNoTree reports whether command is one that never opens the machine's
// tree.
func opensNoTree(command string) bool {
	return command == "morzer" || slices.ContainsFunc(treeFree, func(free string) bool {
		return command == free || strings.HasPrefix(command, free+" ")
	})
}

// guardTree is guardMachineTree for the machine's root at root.
func guardTree(command, root string, elevated bool) error {
	if !elevated {
		return domain.Preflight(nil, "%s opens %s, which only an administrator may open", command, root).
			WithHint("Run as administrator: open the terminal with Run as administrator and run the command again")
	}
	if command == "morzer init" {
		return atomicfs.EnsureProtectedRoot(root)
	}
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		// With no tree there is no installation to lock, and the
		// binary is updated as on Linux with no /etc/morzer.
		if command == "morzer self-update" {
			return nil
		}
		return domain.Preflight(nil, "%s does not exist: morzer is not set up on this machine", root).
			WithHint("run `morzer init` from a terminal opened with Run as administrator")
	}
	return atomicfs.CheckProtectedTree(root)
}

// removeOldManager removes the binary the last self-update moved aside (RFC
// 0079 decision 8). One a manager started before that update still runs
// cannot be removed yet, and is left for a later start.
func removeOldManager() { _ = os.Remove(systemd.ManagerPath() + ".old") }

// tokenElevated reports whether the process's token is elevated, or is SYSTEM's.
func tokenElevated() bool {
	token := windows.GetCurrentProcessToken()
	if token.IsElevated() {
		return true
	}
	user, err := token.GetTokenUser()
	return err == nil && user.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
}

// consoleUID is 0: the console never runs sudo on Windows (RFC 0079 decision
// 31), where the machine's tree admits only an elevated one.
func consoleUID() int { return 0 }
