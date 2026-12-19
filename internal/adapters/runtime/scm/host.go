package scm

import (
	"crypto/sha1" //nolint:gosec // Windows derives a service's SID with SHA-1; nothing here is a secret
	"encoding/binary"
	"strconv"
	"strings"
	"unicode/utf16"
)

// host is what the adapter asks of Windows: the Service Control Manager, the
// installation's local group, and a log folder's access list. host_windows.go
// is the real one; the tests' is a fake.
type host interface {
	// Services is the name of each service SCM holds that begins with prefix.
	Services(prefix string) ([]string, error)
	// Query is a service's state and configuration, and false when SCM holds
	// no service by the name.
	Query(name string) (status, bool, error)
	// Create registers a service, unmarked. Update changes its
	// registration and leaves its display name, and so morzer's stop mark,
	// as it is: only SetStart sets or clears the mark (row 107).
	Create(name string, c config) error
	Update(name string, c config) error
	// SetStart changes the service's start type, leaving the command and
	// account SCM has as they are. It is morzer's stop that disables a
	// service through it, so disabled sets morzer's stop mark and any other
	// start type takes it away, in the same call (row 107).
	SetStart(name string, start startType) error
	// Delete deletes the service, which SCM removes once nothing holds it.
	Delete(name string) error
	Start(name string) error
	// Stop asks the service to stop, and returns without waiting.
	Stop(name string) error
	// Group is the SID of the local group, created first when create and it
	// is absent; "" when it is absent and not create. A group of the name
	// that morzer did not create is refused: its members would read the
	// installation's secrets.
	Group(name string, create bool) (string, error)
	// DeleteGroup deletes the local group when morzer created it, and leaves
	// one it did not.
	DeleteGroup(name string) error
	// Member says the account sid is in the group. Join and Leave add it
	// and take it out, each done when it already is.
	Member(group, sid string) (bool, error)
	Join(group, sid string) error
	Leave(group, sid string) error
	// GiveFolder makes folder, private to SYSTEM and Administrators, and lets
	// each of sids write in it.
	GiveFolder(folder string, sids ...string) error
	// ShowFolder makes folder private to SYSTEM and Administrators, but for
	// the account sid, which may read its access list and attributes, as the
	// runner checks the folder its definition is in, and nothing in it.
	ShowFolder(folder, sid string) error
}

// startType is when SCM starts a service.
type startType int

const (
	startDemand startType = iota
	startAuto
	startDisabled
)

// state is what SCM says a service is doing.
type state int

const (
	stateStopped state = iota
	stateStarting
	stateStopping
	stateRunning
)

// config is a service's registration.
type config struct {
	// Command is the command line SCM runs.
	Command string
	// Account is the account it runs as: "" for its virtual account,
	// NT SERVICE\<name>, or LocalSystem.
	Account string
	Start   startType
	// Restart is the restart policy its recovery actions answer.
	Restart string
	// Stopped is morzer's stop mark, as Query reads it: the service's
	// display name says morzer's stop disabled it, which the next Up
	// enables. SetStart sets it in the call that disables the service, so
	// the two cannot part; a service disabled without it is the operator's
	// (rows 27, 107).
	Stopped bool
}

// status is a service's state, as SCM reports it, with its registration.
type status struct {
	State state
	PID   uint32
	// Win32 is the service's last exit code; Specific its own, read when
	// Win32 is errServiceSpecific.
	Win32, Specific uint32
	Config          config
}

// Windows error codes SCM reports a service with.
const (
	errServiceSpecific     = 1066 // ERROR_SERVICE_SPECIFIC_ERROR
	errServiceNeverStarted = 1077 // ERROR_SERVICE_NEVER_STARTED
	errOperationAborted    = 995  // ERROR_OPERATION_ABORTED: a task's run stopped through SCM
	errMarkedForDelete     = 1072 // ERROR_SERVICE_MARKED_FOR_DELETE
)

// exitCode is the code a stopped service's last run ended with: its own when
// it gave one, and SCM's otherwise.
func (s status) exitCode() int {
	if s.Win32 == errServiceSpecific {
		return int(s.Specific)
	}
	return int(s.Win32)
}

// localSystem is the one account other than its own a service may name.
const localSystem = "LocalSystem"

// prefix begins the name of each service of the installation product.
func prefix(product string) string { return "Morzer." + product + "." }

// serviceName is the SCM name of a service of the installation, and runName
// that of a run of it (p6#11).
func serviceName(product, service string) string { return prefix(product) + service }
func runName(product, service string) string     { return serviceName(product, service) + ".run" }

// groupName is the installation's local group, which every service's account
// joins (p6#3).
func groupName(product string) string { return "Morzer." + product }

// serviceSID is the SID of a service's virtual account, which Windows derives
// from its name alone, so it is known before the service exists: S-1-5-80 and
// the SHA-1 of the name, uppercased, in UTF-16LE, as five little-endian words
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/phases/p6.yaml, p6#10).
func serviceSID(name string) string {
	units := utf16.Encode([]rune(strings.ToUpper(name)))
	b := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(b[2*i:], u)
	}
	sum := sha1.Sum(b) //nolint:gosec // the derivation Windows uses
	out := "S-1-5-80"
	for i := range 5 {
		out += "-" + strconv.FormatUint(uint64(binary.LittleEndian.Uint32(sum[4*i:])), 10)
	}
	return out
}
