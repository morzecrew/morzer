//go:build windows

package scm

import (
	"errors"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// winHost drives this host's Service Control Manager and local groups.
type winHost struct{}

func newHost() host { return winHost{} }

// Errors the calls below take as done, or as absent.
const (
	nerrGroupNotFound     windows.Errno = 2220
	nerrGroupExists       windows.Errno = 2223
	errMemberNotInAlias   windows.Errno = 1377
	errMemberInAlias      windows.Errno = 1378
	errAliasExists        windows.Errno = 1379
	errNoSuchMember       windows.Errno = 1387
	errServiceNotActive   windows.Errno = 1062
	errServiceDoesntExist windows.Errno = 1060
)

// connect opens SCM for one call.
func connect() (*mgr.Mgr, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, domain.Preflight(err, "cannot open the Service Control Manager").
			WithHint("the scm runtime needs an elevated prompt")
	}
	return m, nil
}

// with runs f on the service name, open for one call.
func with(name string, f func(*mgr.Service) error) error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(name)
	if err != nil {
		return domain.RuntimeError(err, "cannot open service %s", name)
	}
	defer func() { _ = s.Close() }()
	return f(s)
}

func (winHost) Services(prefix string) ([]string, error) {
	m, err := connect()
	if err != nil {
		return nil, err
	}
	defer func() { _ = m.Disconnect() }()
	names, err := m.ListServices()
	if err != nil {
		return nil, domain.RuntimeError(err, "cannot list the services SCM holds")
	}
	var out []string
	for _, name := range names {
		if len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
			out = append(out, name)
		}
	}
	return out, nil
}

func (winHost) Query(name string) (status, bool, error) {
	m, err := connect()
	if err != nil {
		return status{}, false, err
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService(name)
	if errors.Is(err, errServiceDoesntExist) {
		return status{}, false, nil
	}
	if err != nil {
		return status{}, false, domain.RuntimeError(err, "cannot open service %s", name)
	}
	defer func() { _ = s.Close() }()
	q, err := s.Query()
	if err != nil {
		return status{}, false, domain.RuntimeError(err, "cannot query service %s", name)
	}
	c, err := s.Config()
	if err != nil {
		return status{}, false, domain.RuntimeError(err, "cannot read the configuration of service %s", name)
	}
	out := status{PID: q.ProcessId, Win32: q.Win32ExitCode, Specific: q.ServiceSpecificExitCode}
	switch q.State {
	case svc.Stopped:
		out.State = stateStopped
	case svc.StartPending:
		out.State = stateStarting
	case svc.StopPending:
		out.State = stateStopping
	default:
		out.State = stateRunning
	}
	out.Config.Command = c.BinaryPathName
	out.Config.Stopped = c.DisplayName == displayName(name, true)
	if strings.EqualFold(c.ServiceStartName, localSystem) {
		out.Config.Account = localSystem
	} else if !strings.EqualFold(c.ServiceStartName, `NT SERVICE\`+name) {
		out.Config.Account = c.ServiceStartName // another's, which Write replaces
	}
	switch c.StartType {
	case mgr.StartAutomatic:
		out.Config.Start = startAuto
	case mgr.StartDisabled:
		out.Config.Start = startDisabled
	default:
		out.Config.Start = startDemand
	}
	return out, true, nil
}

// stoppedMark ends the display name of a service morzer's stop disabled
// (row 107).
const stoppedMark = " (stopped by morzer)"

// displayName is the display name of service name, with morzer's stop mark
// when stopped.
func displayName(name string, stopped bool) string {
	if stopped {
		return name + stoppedMark
	}
	return name
}

// registration is c as SCM takes it.
func registration(name string, c config) (account string, start uint32) {
	account = `NT SERVICE\` + name
	if c.Account == localSystem {
		account = localSystem
	}
	switch c.Start {
	case startAuto:
		start = mgr.StartAutomatic
	case startDisabled:
		start = mgr.StartDisabled
	default:
		start = mgr.StartManual
	}
	return account, start
}

func (winHost) Create(name string, c config) error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer func() { _ = m.Disconnect() }()
	account, start := registration(name, c)
	// No password, not an empty one: SCM refuses a virtual account given
	// one, with error 1057.
	h, err := windows.CreateService(m.Handle, wide(name), wide(displayName(name, false)), windows.SERVICE_ALL_ACCESS,
		windows.SERVICE_WIN32_OWN_PROCESS, start, windows.SERVICE_ERROR_NORMAL, wide(c.Command),
		nil, nil, nil, wide(account), nil)
	if err != nil {
		return domain.RuntimeError(err, "cannot register service %s", name)
	}
	s := &mgr.Service{Name: name, Handle: h}
	defer func() { _ = s.Close() }()
	return recovery(s, c.Restart)
}

func (winHost) Update(name string, c config) error {
	return with(name, func(s *mgr.Service) error {
		account, start := registration(name, c)
		// No password, as Create gives none: a virtual account and
		// LocalSystem take none, and SCM changes either to the other without.
		// The display name is left as it is, morzer's stop mark with it.
		if err := windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, start, windows.SERVICE_NO_CHANGE,
			wide(c.Command), nil, nil, nil, wide(account), nil, nil); err != nil {
			return domain.RuntimeError(err, "cannot update service %s", name)
		}
		if c.Restart == "" {
			return nil // the start type alone, as setStart changes it
		}
		return recovery(s, c.Restart)
	})
}

// The recovery actions' delay, in milliseconds, and the period after which
// SCM counts failures from none again, in seconds (p6#5).
const (
	restartDelay = 5_000
	failureReset = 24 * 60 * 60
)

// recovery sets the actions SCM takes when the service fails: under restart
// on-failure or always three restarts 5 s apart, the count reset after a day,
// for a non-zero exit as for a crash; none under no (row 21, p6#5).
func recovery(s *mgr.Service, restart string) error {
	actions := []windows.SC_ACTION{{}}
	fa := windows.SERVICE_FAILURE_ACTIONS{Actions: &actions[0]} // no count: the actions are deleted
	nonCrash := restart != "no"
	if nonCrash {
		actions = []windows.SC_ACTION{
			{Type: windows.SC_ACTION_RESTART, Delay: restartDelay},
			{Type: windows.SC_ACTION_RESTART, Delay: restartDelay},
			{Type: windows.SC_ACTION_RESTART, Delay: restartDelay},
		}
		fa = windows.SERVICE_FAILURE_ACTIONS{ResetPeriod: failureReset, ActionsCount: 3, Actions: &actions[0]}
	}
	if err := windows.ChangeServiceConfig2(s.Handle, windows.SERVICE_CONFIG_FAILURE_ACTIONS,
		(*byte)(unsafe.Pointer(&fa))); err != nil { //nolint:gosec // the struct the call takes
		return domain.RuntimeError(err, "cannot set the recovery actions of service %s", s.Name)
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(nonCrash); err != nil {
		return domain.RuntimeError(err, "cannot set the recovery actions of service %s", s.Name)
	}
	return nil
}

func (winHost) Delete(name string) error {
	return with(name, func(s *mgr.Service) error {
		if err := s.Delete(); err != nil {
			return domain.RuntimeError(err, "cannot delete service %s", name)
		}
		return nil
	})
}

func (winHost) Start(name string) error {
	return with(name, func(s *mgr.Service) error {
		if err := s.Start(); err != nil {
			return domain.RuntimeError(err, "cannot start service %s", name)
		}
		return nil
	})
}

func (winHost) SetStart(name string, start startType) error {
	return with(name, func(s *mgr.Service) error {
		// The mark and the disable are one call, so neither is ever
		// written without the other (row 107).
		_, st := registration(name, config{Start: start})
		if err := windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, st, windows.SERVICE_NO_CHANGE,
			nil, nil, nil, nil, nil, nil, wide(displayName(name, start == startDisabled))); err != nil {
			return domain.RuntimeError(err, "cannot change how service %s starts", name)
		}
		return nil
	})
}

func (winHost) Stop(name string) error {
	return with(name, func(s *mgr.Service) error {
		if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, errServiceNotActive) {
			return domain.RuntimeError(err, "cannot stop service %s", name)
		}
		return nil
	})
}

var (
	netapi32                = windows.NewLazySystemDLL("netapi32.dll")
	netLocalGroupAdd        = netapi32.NewProc("NetLocalGroupAdd")
	netLocalGroupDel        = netapi32.NewProc("NetLocalGroupDel")
	netLocalGroupAddMembers = netapi32.NewProc("NetLocalGroupAddMembers")
	netLocalGroupDelMembers = netapi32.NewProc("NetLocalGroupDelMembers")
	netLocalGroupGetMembers = netapi32.NewProc("NetLocalGroupGetMembers")
	netLocalGroupGetInfo    = netapi32.NewProc("NetLocalGroupGetInfo")
)

// localGroupInfo1 is LOCALGROUP_INFO_1, and localGroupMembersInfo0
// LOCALGROUP_MEMBERS_INFO_0.
type (
	localGroupInfo1        struct{ name, comment *uint16 }
	localGroupMembersInfo0 struct{ sid *windows.SID }
)

// ownComment is the comment morzer gives the installation's group, which
// tells it from a group of the same name morzer did not create.
func ownComment(name string) string {
	return "The services of the morzer installation " + strings.TrimPrefix(name, "Morzer.")
}

func (h winHost) Group(name string, create bool) (string, error) {
	sid, err := groupSID(name)
	if err != nil {
		return "", err
	}
	if sid != "" {
		// Its members would read every secret that names no service: one
		// morzer did not create is refused.
		switch ours, err := ownGroup(name); {
		case err != nil:
			return "", err
		case !ours:
			return "", domain.Preflight(nil, "a local group %s is here that morzer did not create, and its "+
				"members would read the installation's secrets", name).
				WithHint("rename or remove that group, then run this again")
		}
		return sid, nil
	}
	if !create {
		return "", nil
	}
	info := localGroupInfo1{name: wide(name), comment: wide(ownComment(name))}
	r, _, _ := netLocalGroupAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0) //nolint:gosec // LOCALGROUP_INFO_1, as the call takes it
	switch e := windows.Errno(r); e {
	case 0:
	case nerrGroupExists, errAliasExists:
		// Made since it was looked up, by somebody else as like as not: it
		// is taken only as one found is.
		return h.Group(name, false)
	default:
		return "", domain.RuntimeError(e, "cannot create the local group %s", name)
	}
	if sid, err = groupSID(name); err == nil && sid == "" {
		err = domain.RuntimeError(nil, "the local group %s was created and cannot be found", name)
	}
	return sid, err
}

// ownGroup says the local group name carries the comment morzer gives the
// installation's group.
func ownGroup(name string) (bool, error) {
	var buf *localGroupInfo1
	r, _, _ := netLocalGroupGetInfo.Call(0, uintptr(unsafe.Pointer(wide(name))), 1, uintptr(unsafe.Pointer(&buf))) //nolint:gosec // the group's name and the buffer the call fills
	if e := windows.Errno(r); e != 0 {
		return false, domain.RuntimeError(e, "cannot read the local group %s", name)
	}
	defer func() { _ = windows.NetApiBufferFree((*byte)(unsafe.Pointer(buf))) }() //nolint:gosec // the buffer the call allocated
	return windows.UTF16PtrToString(buf.comment) == ownComment(name), nil
}

// groupSID is the SID of the local group name, or "" when there is none.
func groupSID(name string) (string, error) {
	sid, _, kind, err := windows.LookupSID("", name)
	switch {
	case errors.Is(err, windows.ERROR_NONE_MAPPED):
		return "", nil
	case err != nil:
		return "", domain.RuntimeError(err, "cannot look up the local group %s", name)
	case kind != windows.SidTypeAlias:
		return "", domain.Preflight(nil, "an account named %s is here and is not a local group, "+
			"so the installation's services cannot share it", name).
			WithHint("rename or remove that account, then run this again")
	}
	return sid.String(), nil
}

func (winHost) DeleteGroup(name string) error {
	if sid, err := groupSID(name); err != nil || sid == "" {
		return err
	}
	// One morzer did not create is somebody else's, and stays.
	if ours, err := ownGroup(name); err != nil || !ours {
		return err
	}
	r, _, _ := netLocalGroupDel.Call(0, uintptr(unsafe.Pointer(wide(name)))) //nolint:gosec // the group's name, as the call takes it
	if e := windows.Errno(r); e != 0 && e != nerrGroupNotFound {
		return domain.RuntimeError(e, "cannot delete the local group %s", name)
	}
	return nil
}

func (winHost) Member(group, sid string) (bool, error) {
	want, err := windows.StringToSid(sid)
	if err != nil {
		return false, domain.Internal(err, "%s is not a SID", sid)
	}
	var buf *localGroupMembersInfo0
	var read, total uint32
	r, _, _ := netLocalGroupGetMembers.Call(0, uintptr(unsafe.Pointer(wide(group))), 0, uintptr(unsafe.Pointer(&buf)), uintptr(maxPreferredLength), uintptr(unsafe.Pointer(&read)), uintptr(unsafe.Pointer(&total)), 0) //nolint:gosec // the group, and what the call fills
	if e := windows.Errno(r); e != 0 {
		return false, domain.RuntimeError(e, "cannot read the members of the local group %s", group)
	}
	if buf == nil {
		return false, nil
	}
	defer func() { _ = windows.NetApiBufferFree((*byte)(unsafe.Pointer(buf))) }() //nolint:gosec // the buffer the call allocated

	members := unsafe.Slice(buf, read) //nolint:gosec // the members the call wrote
	for _, m := range members {
		if m.sid.Equals(want) {
			return true, nil
		}
	}
	return false, nil
}

// maxPreferredLength is MAX_PREFERRED_LENGTH: every member in one buffer.
const maxPreferredLength = ^uint32(0)

func (winHost) Join(group, sid string) error {
	return members(netLocalGroupAddMembers, group, sid, errMemberInAlias)
}

func (winHost) Leave(group, sid string) error {
	return members(netLocalGroupDelMembers, group, sid, errMemberNotInAlias, nerrGroupNotFound, errNoSuchMember)
}

// members adds sid to group, or takes it out, through call; an error in done
// is what was asked for already.
func members(call *windows.LazyProc, group, sid string, done ...windows.Errno) error {
	s, err := windows.StringToSid(sid)
	if err != nil {
		return domain.Internal(err, "%s is not a SID", sid)
	}
	info := localGroupMembersInfo0{sid: s}
	r, _, _ := call.Call(0, uintptr(unsafe.Pointer(wide(group))), 0, uintptr(unsafe.Pointer(&info)), 1) //nolint:gosec // the group and LOCALGROUP_MEMBERS_INFO_0, as the call takes them
	if e := windows.Errno(r); e != 0 && !slices.Contains(done, e) {
		return domain.RuntimeError(e, "cannot change the members of the local group %s", group)
	}
	return nil
}

// GiveFolder makes folder, then gives it SYSTEM's and Administrators' full
// control and each of sids modify, inheritance off, so a service's account
// writes and rotates its log there and nowhere else (row 100).
func (winHost) GiveFolder(folder string, sids ...string) error {
	var aces string
	for _, sid := range sids {
		aces += "(A;OICI;0x1301bf;;;" + sid + ")" // modify
	}
	return setFolder(folder, aces)
}

func (winHost) ShowFolder(folder, sid string) error {
	return setFolder(folder, "(A;;0x120080;;;"+sid+")") // READ_CONTROL, FILE_READ_ATTRIBUTES and SYNCHRONIZE
}

// setFolder makes folder and gives it the access list of the machine's tree
// and aces.
func setFolder(folder, aces string) error {
	if err := atomicfs.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)" + aces)
	if err != nil {
		return domain.Internal(err, "cannot build the access list for %s", folder)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return domain.Internal(err, "cannot build the access list for %s", folder)
	}
	if err := windows.SetNamedSecurityInfo(folder, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return domain.Internal(err, "cannot set the access list of %s", folder)
	}
	return nil
}

// wide is s for a Windows call; s holds no NUL.
func wide(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}
