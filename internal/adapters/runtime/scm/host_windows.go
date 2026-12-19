//go:build windows

package scm

import (
	"errors"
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
	h, err := windows.CreateService(m.Handle, wide(name), wide(name), windows.SERVICE_ALL_ACCESS,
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
		if err := windows.ChangeServiceConfig(s.Handle, windows.SERVICE_NO_CHANGE, start, windows.SERVICE_NO_CHANGE,
			wide(c.Command), nil, nil, nil, wide(account), nil, wide(name)); err != nil {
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
)

// localGroupInfo1 is LOCALGROUP_INFO_1, and localGroupMembersInfo0
// LOCALGROUP_MEMBERS_INFO_0.
type (
	localGroupInfo1        struct{ name, comment *uint16 }
	localGroupMembersInfo0 struct{ sid *windows.SID }
)

func (winHost) Group(name string, create bool) (string, error) {
	sid, err := groupSID(name)
	if sid != "" || err != nil || !create {
		return sid, err
	}
	info := localGroupInfo1{name: wide(name), comment: wide("The services of the morzer installation " +
		strings.TrimPrefix(name, "Morzer."))}
	r, _, _ := netLocalGroupAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0) //nolint:gosec // LOCALGROUP_INFO_1, as the call takes it
	if e := windows.Errno(r); e != 0 && e != nerrGroupExists && e != errAliasExists {
		return "", domain.RuntimeError(e, "cannot create the local group %s", name)
	}
	if sid, err = groupSID(name); err == nil && sid == "" {
		err = domain.RuntimeError(nil, "the local group %s was created and cannot be found", name)
	}
	return sid, err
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
	r, _, _ := netLocalGroupDel.Call(0, uintptr(unsafe.Pointer(wide(name)))) //nolint:gosec // the group's name, as the call takes it
	if e := windows.Errno(r); e != 0 && e != nerrGroupNotFound {
		return domain.RuntimeError(e, "cannot delete the local group %s", name)
	}
	return nil
}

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
	if e := windows.Errno(r); e != 0 {
		for _, d := range done {
			if e == d {
				return nil
			}
		}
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
