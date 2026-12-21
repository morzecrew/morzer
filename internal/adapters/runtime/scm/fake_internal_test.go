//go:build !windows

package scm

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"

	"github.com/morzecrew/morzer/internal/domain"
)

// fakeSCM answers as SCM does, from what it was told: a start runs the
// service, which runs until stopped, unless it is a run's own service (a name
// ending `.run`), which writes task's streams to the files its definition
// names and stops with task's codes at once. A deleted service lingers for
// lingers more queries, as SCM keeps one while a handle is open.
type fakeSCM struct {
	// foreign has Group refuse the group it holds as one morzer did not create.
	foreign  bool
	mu       sync.Mutex
	services map[string]*fakeService
	groups   map[string]map[string]bool
	folders  map[string][]string
	shown    map[string]string
	calls    []string
	refuse   map[string]error
	fails    map[string]uint32 // a service that stops as it starts, with this code
	pending  map[string]bool   // a service that stays start-pending
	// queried is what happens to a service as it is next queried, and given
	// what happens as a folder is given to an account, which a write does
	// before it reads the service.
	queried map[string]func(*fakeService)
	given   map[string]func()
	task    fakeTask
	lingers int
	nextPid uint32
}

type fakeService struct {
	st      status
	deleted int // queries left before it is gone; -1 while not deleted
}

// fakeTask is what a run does.
type fakeTask struct {
	stdout, stderr  string
	win32, specific uint32
	hangs           bool
}

func newFakeSCM() *fakeSCM {
	return &fakeSCM{services: map[string]*fakeService{}, groups: map[string]map[string]bool{},
		folders: map[string][]string{}, shown: map[string]string{}, refuse: map[string]error{}, fails: map[string]uint32{},
		pending: map[string]bool{}, queried: map[string]func(*fakeService){}, given: map[string]func(){}}
}

func (f *fakeSCM) did(call string) error {
	f.calls = append(f.calls, call)
	return f.refuse[call]
}

// took is the calls since the last took, queries left out.
func (f *fakeSCM) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func (f *fakeSCM) Services(prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refuse["Services"]; err != nil {
		return nil, err
	}
	var out []string
	for name := range f.services {
		if strings.HasPrefix(name, prefix) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeSCM) Query(name string) (status, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.refuse["Query "+name]; err != nil {
		return status{}, false, err
	}
	s, ok := f.services[name]
	if !ok {
		return status{}, false, nil
	}
	if s.deleted >= 0 {
		if s.deleted == 0 {
			delete(f.services, name)
			delete(f.queried, name)
			return status{}, false, nil
		}
		s.deleted--
	}
	if then, ok := f.queried[name]; ok {
		delete(f.queried, name)
		then(s)
	}
	return s.st, true, nil
}

func (f *fakeSCM) Create(name string, c config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.did("Create " + name); err != nil {
		return err
	}
	if _, ok := f.services[name]; ok {
		return errors.New("the service exists")
	}
	f.services[name] = &fakeService{st: status{Win32: errServiceNeverStarted, Config: c}, deleted: -1}
	return nil
}

func (f *fakeSCM) Update(name string, c config) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.did("Update " + name); err != nil {
		return err
	}
	s, ok := f.services[name]
	if !ok {
		return errors.New("no such service")
	}
	if c.Restart == "" {
		c.Restart = s.st.Config.Restart
	}
	c.Stopped = s.st.Config.Stopped // the display name is left as it is
	s.st.Config = c
	return nil
}

func (f *fakeSCM) SetStart(name string, start startType) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.did("SetStart " + name); err != nil {
		return err
	}
	s, ok := f.services[name]
	if !ok {
		return errors.New("no such service")
	}
	s.st.Config.Start, s.st.Config.Stopped = start, start == startDisabled
	return nil
}

func (f *fakeSCM) Delete(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.did("Delete " + name); err != nil {
		return err
	}
	f.services[name].deleted = f.lingers
	return nil
}

func (f *fakeSCM) Start(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.did("Start " + name); err != nil {
		return err
	}
	s := f.services[name]
	if s.st.Config.Start == startDisabled {
		return errors.New("the service is disabled")
	}
	if code, ok := f.fails[name]; ok {
		s.st.State, s.st.Win32 = stateStopped, code
		return nil
	}
	if f.pending[name] {
		s.st.State = stateStarting
		return nil
	}
	if !strings.HasSuffix(name, ".run") || f.task.hangs {
		f.nextPid++
		s.st.State, s.st.PID = stateRunning, 100+f.nextPid
		return nil
	}
	quoted := strings.Split(s.st.Config.Command, `"`)
	data, err := os.ReadFile(quoted[len(quoted)-2]) // the definition, last on the command line
	if err != nil {
		return err
	}
	var d runner.Definition
	if err := json.Unmarshal(data, &d); err != nil {
		return err
	}
	// The runner ends the service before the program runs when it cannot
	// make a stream's file.
	if errors.Join(os.WriteFile(d.Stdout, []byte(f.task.stdout), 0o600),
		os.WriteFile(d.Stderr, []byte(f.task.stderr), 0o600)) != nil {
		s.st.State, s.st.Win32 = stateStopped, 5 // ERROR_ACCESS_DENIED, say
		return nil
	}
	s.st.State, s.st.Win32, s.st.Specific = stateStopped, f.task.win32, f.task.specific
	return nil
}

func (f *fakeSCM) Stop(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.did("Stop " + name); err != nil {
		return err
	}
	s := f.services[name]
	s.st.State, s.st.PID, s.st.Win32 = stateStopped, 0, 0
	return nil
}

func (f *fakeSCM) Group(name string, create bool) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[name]; ok && f.foreign {
		return "", domain.Preflight(nil, "a local group %s is here that morzer did not create", name).
			WithHint("rename or remove that group, then run this again")
	}
	if _, ok := f.groups[name]; !ok {
		if !create {
			return "", nil
		}
		f.calls = append(f.calls, "Group "+name)
		f.groups[name] = map[string]bool{}
	}
	return "S-1-5-21-" + name, nil
}

func (f *fakeSCM) DeleteGroup(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.groups, name)
	return f.did("DeleteGroup " + name)
}

func (f *fakeSCM) Member(group, sid string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.groups[group] == nil {
		return false, errors.New("no such group")
	}
	return f.groups[group][sid], nil
}

// Join adds sid, then answers with the refusal of "Join sid", as an Up
// stopped once the account had joined.
func (f *fakeSCM) Join(group, sid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.groups[group] == nil {
		return errors.New("no such group")
	}
	if !f.groups[group][sid] {
		f.calls = append(f.calls, "Join "+sid)
	}
	f.groups[group][sid] = true
	return f.refuse["Join "+sid]
}

func (f *fakeSCM) Leave(group, sid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.groups[group][sid] {
		f.calls = append(f.calls, "Leave "+sid)
		delete(f.groups[group], sid)
	}
	return nil
}

func (f *fakeSCM) ShowFolder(folder, sid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown[folder] = sid
	return nil
}

func (f *fakeSCM) GiveFolder(folder string, sids ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.folders[folder] = sids
	for _, sid := range sids {
		if then, ok := f.given[sid]; ok {
			delete(f.given, sid)
			then()
		}
	}
	return os.MkdirAll(folder, 0o700)
}
