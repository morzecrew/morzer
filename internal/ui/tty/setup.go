package tty

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"

	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// The setup screen (§5.6): a form for init or installation import, its answers
// kept in memory and never written, beside the command line it builds and
// init's read-only checks. The command is reviewed with its own --dry-run and
// handed the terminal as any other (§5.5): the console itself writes nothing.

// ConsoleSetup is the setup screen's half in the CLI. With Action nil the
// console offers no setup, as under --config. Its command is reviewed and
// handed over through ConsoleAct, with no product.
type ConsoleSetup struct {
	// Release reads what a local bundle declares; nothing is fetched (p4#6).
	Release func(ctx context.Context, release string) (SetupRelease, error)
	// Runtimes is each runtime this manager drives, and whether it is found.
	Runtimes func(ctx context.Context) ([]ops.RuntimeFound, error)
	// Checks runs init's read-only checks for the answers (p4#3).
	Checks func(ctx context.Context, answers SetupAnswers) ([]events.CheckResult, error)
	// Action is the command for the answers, from the allowlist.
	Action func(answers SetupAnswers) (ConsoleAction, error)
}

// SetupRelease is what a local bundle declares that the form offers.
type SetupRelease struct {
	Profiles, Runtimes []string
}

// SetupKind is what a setup makes: its tab.
type SetupKind int

const (
	SetupNew SetupKind = iota
	SetupExport
	SetupBackup
	SetupJoin
	setupKinds
)

var setupNames = [setupKinds]string{"New", "Rebuild from an export", "Rebuild from a backup", "Join a fleet"}

var setupAbout = [setupKinds]string{
	"`morzer init`: a new installation of a release.",
	"`morzer installation import`: this machine takes over an installation, from the file `installation export` wrote.",
	"`morzer installation import --from-backup`: this machine takes over an installation, from a backup that carries it.",
	"`morzer init` with the fleet's sync flags: a new installation that publishes its row to the fleet's repository.",
}

// SetupAnswers are the form's answers.
type SetupAnswers struct {
	Kind SetupKind
	// Init is init's options, for New and Join.
	Init ops.InitOptions
	// A rebuild's: the export, or the backup by id ("" the newest that
	// carries the installation), on this machine or on Target.
	Export, Identity, Backup, Target, CredentialsFile string
}

// setupFields are what the form's fields write, as typed.
type setupFields struct {
	release, product, profile, runtime, domains, recovery, recipient string
	syncTarget, syncRecipient                                        string
	export, identity, backup, target, credentials                    string
}

func (f *setupFields) answers(kind SetupKind) SetupAnswers {
	trim := strings.TrimSpace
	a := SetupAnswers{Kind: kind}
	switch kind {
	case SetupExport, SetupBackup:
		if kind == SetupExport {
			a.Export = trim(f.export)
		} else {
			a.Backup, a.Target, a.CredentialsFile = trim(f.backup), trim(f.target), trim(f.credentials)
		}
		a.Identity = trim(f.identity)
		return a
	}
	o := ops.InitOptions{
		Product: trim(f.product), ReleasePath: trim(f.release), Runtime: f.runtime,
		NoRecoveryKey: f.recovery == "none",
		// init's own defaults, so the line does not restate them.
		InstallUnits: true, GenerateSecrets: true,
	}
	if p := trim(f.profile); p != "" {
		o.Profiles = []string{p}
	}
	for d := range strings.SplitSeq(f.domains, ",") {
		if d = trim(d); d != "" {
			o.Domains = append(o.Domains, d)
		}
	}
	if f.recovery == "key" {
		o.RecoveryRecipient = trim(f.recipient)
	}
	if kind == SetupJoin {
		o.SyncTarget, o.SyncRecipient = trim(f.syncTarget), trim(f.syncRecipient)
	}
	a.Init = o
	return a
}

// setupStep is the rail's name for each field.
var setupStep = map[string]string{
	"release": "Release", "product": "Product", "profile": "Profile", "profile-typed": "Profile",
	"runtime": "Runtime", "domains": "Domain", "recovery": "Recovery key", "recipient": "Recovery key",
	"sync-target": "Fleet", "sync-recipient": "Fleet",
	"export": "Export", "identity": "Identity", "backup": "Backup", "target": "Target", "credentials": "Target",
}

func setupRail(kind SetupKind) []string {
	switch kind {
	case SetupExport:
		return []string{"Export", "Identity", "Review"}
	case SetupBackup:
		return []string{"Identity", "Backup", "Target", "Review"}
	case SetupJoin:
		return []string{"Release", "Product", "Profile", "Runtime", "Domain", "Recovery key", "Fleet", "Review"}
	}
	return []string{"Release", "Product", "Profile", "Runtime", "Domain", "Recovery key", "Review"}
}

// setupState is the setup screen while it is shown.
type setupState struct {
	gen    int
	kind   SetupKind
	inForm bool
	fields setupFields
	form   *huh.Form
	// The selects whose options are read: they change as the reads land.
	profiles, runtimeSel *huh.Select[string]
	pages                []setupPage
	focus                string // the field last focused

	release    SetupRelease
	releaseFor string
	runtimes   []ops.RuntimeFound
	// autoRuntime is the runtime the step chose, not the operator: chosen
	// again as the reads land.
	autoRuntime string
	checks      []events.CheckResult
	checksErr   error
	checkedFor  string
	checking    bool
	action      ConsoleAction
	actionErr   error

	// handed is a command of setup's given the terminal; before, the
	// installations listed then. waiting, it finished, and the console
	// opens on the installation it made once the list is read again.
	handed  bool
	before  map[string]bool
	waiting bool
	// failed is how its last command ended, when it did not finish.
	failed string
}

// setupPage is one step's group and its fields, to size the group to them.
type setupPage struct {
	group  *huh.Group
	fields []huh.Field
}

// fit sizes each page to its fields as they are drawn now. huh sizes a group
// once, as it is made, at its own width and with the options it had then.
func (s *setupState) fit() {
	for _, p := range s.pages {
		h := 2 // room for a field's error under it
		for i, f := range p.fields {
			if i > 0 {
				h++
			}
			h += lipgloss.Height(f.View())
		}
		p.group.WithHeight(h)
	}
}

type setupRuntimesMsg struct {
	gen      int
	runtimes []ops.RuntimeFound
}

type setupReleaseMsg struct {
	gen     int
	release string
	read    SetupRelease
}

type setupChecksMsg struct {
	gen     int
	key     string
	results []events.CheckResult
	err     error
}

// canSetUp is whether the console offers setup: not under --config, and only
// where it can hand a command over.
func (m *consoleModel) canSetUp() bool {
	return m.setup.Action != nil && m.act.Review != nil && m.act.HandOver != nil
}

// openSetup shows the setup screen on its tabs, and reads the runtimes.
func (m *consoleModel) openSetup() tea.Cmd {
	if !m.canSetUp() {
		return nil
	}
	m.closeAct()
	m.nav.help = false
	m.setupGen++
	s := &setupState{gen: m.setupGen, fields: setupFields{recovery: "key"}}
	if k := m.setupKept; k != nil {
		// Kept while the console runs, never written (§5.6).
		s.fields, s.kind = k.fields, k.kind
	}
	m.settingUp = s
	if m.setup.Runtimes == nil {
		return nil
	}
	read, gen := m.setup.Runtimes, s.gen
	ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
	return func() tea.Msg {
		defer stop()
		found, _ := read(ctx)
		return setupRuntimesMsg{gen: gen, runtimes: found}
	}
}

// startForm opens the chosen tab's form, its answers as they were left.
func (m *consoleModel) startForm() tea.Cmd {
	s := m.settingUp
	s.inForm, s.focus = true, ""
	s.form = m.buildForm(s)
	return tea.Batch(s.form.Init(), m.setupChanged())
}

// formWidth is the form's, in the main area beside the rail (row 22).
func (m *consoleModel) formWidth() int {
	if w := m.mainWidth(); w >= consoleWide {
		return max(40, w*11/20-4)
	}
	return max(30, m.mainWidth()-4)
}

func required(what string) func(string) error {
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return errors.New(what + " is needed")
		}
		return nil
	}
}

// buildForm is the tab's fields, one step a page. There is no secret input
// and no key generation (decision 3): a recovery key is a public one the
// operator has, a file is named by its path, and trust in a release's key is
// init's own question (decision 17).
func (m *consoleModel) buildForm(s *setupState) *huh.Form {
	f := &s.fields
	input := func(key, title, about string, v *string, check func(string) error) *huh.Input {
		in := huh.NewInput().Key(key).Title(title).Description(about).Value(v)
		if check != nil {
			in = in.Validate(check)
		}
		return in
	}
	s.pages = nil
	page := func(fields ...huh.Field) *huh.Group {
		g := huh.NewGroup(fields...)
		s.pages = append(s.pages, setupPage{g, fields})
		return g
	}
	var pages []*huh.Group
	switch s.kind {
	case SetupNew, SetupJoin:
		s.profiles = huh.NewSelect[string]().Key("profile").Title("Deployment profile").
			Options(m.profileOptions(s)...).Value(&f.profile)
		s.runtimeSel = huh.NewSelect[string]().Key("runtime").Title("Runtime").
			Description("Where the services run. Found: this machine has every tool it needs.").
			Options(m.runtimeOptions(s)...).Value(&f.runtime)
		m.setRuntimeOptions(s)
		pages = append(pages,
			page(input("release", "Release", "A bundle's path, or a registry reference.", &f.release, required("a release"))),
			page(input("product", "Product", "The installation's name on this machine.", &f.product, required("a name"))),
			page(s.profiles).WithHideFunc(func() bool { return len(s.release.Profiles) == 0 }),
			page(input("profile-typed", "Deployment profile",
				"Empty for none. The release is not a bundle on this machine, so its profiles are not listed.",
				&f.profile, nil)).WithHideFunc(func() bool { return len(s.release.Profiles) > 0 }),
			page(s.runtimeSel),
			page(input("domains", "Domains", "Comma-separated; empty for none.", &f.domains, nil)),
			page(huh.NewSelect[string]().Key("recovery").Title("Recovery key").
				Description("A public age key whose private half you keep off this machine, to recover the "+
					"secrets with. To make one, in another terminal, ideally on another machine: "+
					"morzer secret recipients generate-recovery-key <path>. With none, losing this machine "+
					"loses its secrets.").
				Options(huh.NewOption("an age public key I have", "key"), huh.NewOption("no recovery key", "none")).
				Value(&f.recovery)),
			page(input("recipient", "Recovery key", "The public key, which starts age1.", &f.recipient, required("the public key"))).
				WithHideFunc(func() bool { return f.recovery != "key" }),
		)
		if s.kind == SetupJoin {
			pages = append(pages, page(
				input("sync-target", "Fleet repository", "The repository the fleet's rows are published to. "+
					"The authority's signing keys are not set here: type "+
					"morzer config set sync.authority=<its public keys> once it exists.", &f.syncTarget, required("the repository")),
				input("sync-recipient", "Sync recipient", "Empty for none.", &f.syncRecipient, nil),
			))
		}
	case SetupExport:
		pages = append(pages,
			page(input("export", "Export", "The file `installation export` wrote.", &f.export, required("the export"))),
			page(input("identity", "Recovery identity", "The private age identity's file, which decrypts it. "+
				"Its path: the console does not read it.", &f.identity, required("the identity's file"))))
	case SetupBackup:
		pages = append(pages,
			page(input("identity", "Recovery identity", "The private age identity's file, which decrypts the backup. "+
				"Its path: the console does not read it.", &f.identity, required("the identity's file"))),
			page(input("backup", "Backup", "Its id; empty for the newest that carries the installation.", &f.backup, nil)),
			page(input("target", "Target", "Where the backup is, if not on this machine.", &f.target, nil),
				input("credentials", "Credentials file", "For the target, where the store that held them is gone.", &f.credentials, nil)))
	}
	form := huh.NewForm(pages...).WithTheme(m.formTheme()).WithShowHelp(false).WithWidth(m.formWidth())
	s.fit()
	return form
}

// formTheme is huh's plain theme, in ASCII where the console is (T11).
func (m *consoleModel) formTheme() huh.Theme {
	ascii := !m.palette.Unicode
	return huh.ThemeFunc(func(dark bool) *huh.Styles {
		t := huh.ThemeBase(dark)
		if ascii {
			t.Focused.Base = t.Focused.Base.BorderStyle(lipgloss.ASCIIBorder())
			t.Focused.Card = t.Focused.Base
			t.Focused.NextIndicator = t.Focused.NextIndicator.SetString("->")
			t.Focused.PrevIndicator = t.Focused.PrevIndicator.SetString("<-")
			t.Focused.SelectedPrefix = t.Focused.SelectedPrefix.SetString("[*] ")
			t.Blurred.SelectedPrefix = t.Focused.SelectedPrefix
		}
		return t
	})
}

func (m *consoleModel) profileOptions(s *setupState) []huh.Option[string] {
	out := []huh.Option[string]{huh.NewOption("none", "")}
	for _, p := range s.release.Profiles {
		out = append(out, huh.NewOption(clean(p), p))
	}
	return out
}

// runtimeOptions are the release's runtimes, or with none read every one this
// manager drives, each marked found or not on this machine.
func (m *consoleModel) runtimeOptions(s *setupState) []huh.Option[string] {
	names := s.release.Runtimes
	if len(names) == 0 {
		for _, r := range s.runtimes {
			names = append(names, r.Name)
		}
	}
	// A local bundle names its runtimes, and the command always carries
	// the one chosen (§5.6). Unread, init picks the one the release names.
	var out []huh.Option[string]
	if len(s.release.Runtimes) == 0 {
		out = append(out, huh.NewOption("as the release names it", ""))
	}
	for _, n := range names {
		label := n
		if i := slices.IndexFunc(s.runtimes, func(r ops.RuntimeFound) bool { return r.Name == n }); i >= 0 {
			if s.runtimes[i].Found {
				label += " (found)"
			} else {
				label += " (not found: " + s.runtimes[i].Problem + ")"
			}
		}
		out = append(out, huh.NewOption(ui.Truncate(clean(label), 70, m.g().more), n))
	}
	return out
}

// setRuntimeOptions gives the runtime step the options as read, its answer
// kept where it is still one of them, else the first runtime found here.
func (m *consoleModel) setRuntimeOptions(s *setupState) {
	opts := m.runtimeOptions(s)
	if len(opts) == 0 {
		return
	}
	kept := slices.ContainsFunc(opts, func(o huh.Option[string]) bool { return o.Value == s.fields.runtime })
	if !kept || s.fields.runtime == s.autoRuntime {
		s.fields.runtime = opts[0].Value
		for _, o := range opts {
			if slices.ContainsFunc(s.runtimes, func(r ops.RuntimeFound) bool { return r.Name == o.Value && r.Found }) {
				s.fields.runtime = o.Value
				break
			}
		}
		s.autoRuntime = s.fields.runtime
	}
	s.runtimeSel.Options(opts...)
}

// setupKey is a key on the setup screen's tabs.
func (m *consoleModel) setupKey(k string) tea.Cmd {
	s := m.settingUp
	switch k {
	case "q", "ctrl+c":
		return m.quit()
	case "esc":
		// Where there is nothing else to show, setup is the screen.
		m.leaveSetup()
	case "left", "h", "shift+tab":
		s.kind = (s.kind + setupKinds - 1) % setupKinds
	case "right", "l", "tab":
		s.kind = (s.kind + 1) % setupKinds
	case "1", "2", "3", "4":
		s.kind = SetupKind(k[0] - '1')
	case "enter":
		return m.startForm()
	case "r":
		// As the status bar offers: the installations, read again.
		return m.readInventory()
	}
	return nil
}

// setupFormKey is a key in the form: esc goes back to the tabs, answers kept.
func (m *consoleModel) setupFormKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "ctrl+c":
		return m.quit()
	case "ctrl+p":
		// The palette over the form, as on its tabs (#790); ? is typed.
		return m.key("ctrl+p")
	case "esc":
		m.settingUp.inForm = false
		return nil
	}
	return m.formUpdate(msg)
}

// formUpdate hands the form a message, and acts on what it changed.
func (m *consoleModel) formUpdate(msg tea.Msg) tea.Cmd {
	s := m.settingUp
	if s.form.State != huh.StateNormal {
		// Done: its review is open, or the form is built again.
		return nil
	}
	model, cmd := s.form.Update(msg)
	if f, ok := model.(*huh.Form); ok {
		s.form = f
	}
	cmds := []tea.Cmd{cmd, m.setupChanged()}
	if s.form.State == huh.StateCompleted {
		cmds = append(cmds, m.reviewSetup())
	}
	return tea.Batch(cmds...)
}

// setupChanged builds the command line again, and when the operator moves on
// from a field, reads the release and runs the checks again for what changed.
func (m *consoleModel) setupChanged() tea.Cmd {
	s := m.settingUp
	answers := s.fields.answers(s.kind)
	s.action, s.actionErr = m.setup.Action(answers)
	focus := ""
	if f := s.form.GetFocusedField(); f != nil {
		focus = f.GetKey()
	}
	moved := focus != s.focus || s.form.State == huh.StateCompleted
	s.focus = focus
	if !moved {
		return nil
	}
	return m.setupReads(answers)
}

// setupReads reads the release and runs the checks again for answers that
// changed what they read.
func (m *consoleModel) setupReads(answers SetupAnswers) tea.Cmd {
	s := m.settingUp
	if s.kind != SetupNew && s.kind != SetupJoin {
		return nil
	}
	var cmds []tea.Cmd
	base, gen := m.ctx, s.gen
	if r := answers.Init.ReleasePath; r != s.releaseFor && m.setup.Release != nil {
		s.releaseFor = r
		read := m.setup.Release
		cmds = append(cmds, func() tea.Msg {
			ctx, stop := context.WithTimeout(base, consoleTimeout)
			defer stop()
			got, _ := read(ctx, r)
			return setupReleaseMsg{gen: gen, release: r, read: got}
		})
	}
	if key := answers.Init.ReleasePath + "\x00" + answers.Init.Runtime; key != s.checkedFor && m.setup.Checks != nil {
		s.checkedFor, s.checking = key, true
		check := m.setup.Checks
		cmds = append(cmds, func() tea.Msg {
			ctx, stop := context.WithTimeout(base, consoleTimeout)
			defer stop()
			results, err := check(ctx, answers)
			return setupChecksMsg{gen: gen, key: key, results: results, err: err}
		})
	}
	return tea.Batch(cmds...)
}

// setupUpdate lands a setup read.
func (m *consoleModel) setupUpdate(msg tea.Msg) tea.Cmd {
	s := m.settingUp
	switch msg := msg.(type) {
	case setupRuntimesMsg:
		if s == nil || msg.gen != s.gen {
			return nil
		}
		s.runtimes = msg.runtimes
		if s.runtimeSel != nil {
			m.setRuntimeOptions(s)
			s.fit()
			return m.setupAnswered()
		}
	case setupReleaseMsg:
		if s == nil || msg.gen != s.gen || msg.release != s.releaseFor {
			return nil
		}
		s.release = msg.read
		if s.profiles != nil {
			opts := m.profileOptions(s)
			if !slices.ContainsFunc(opts, func(o huh.Option[string]) bool { return o.Value == s.fields.profile }) {
				// Not this release's: none, before the options change, or
				// the select keeps an index past their end.
				s.fields.profile = ""
			}
			s.profiles.Options(opts...)
			m.setRuntimeOptions(s)
			s.fit()
			return m.setupAnswered()
		}
	case setupChecksMsg:
		if s == nil || msg.gen != s.gen || msg.key != s.checkedFor {
			return nil
		}
		s.checks, s.checksErr, s.checking = msg.results, msg.err, false
	}
	return nil
}

// setupAnswered is a read that changed an answer the step chose: the command
// built again, and what it reads read again.
func (m *consoleModel) setupAnswered() tea.Cmd {
	s := m.settingUp
	answers := s.fields.answers(s.kind)
	s.action, s.actionErr = m.setup.Action(answers)
	return m.setupReads(answers)
}

// reviewSetup is the form done: its command's review, as the palette's
// commands are reviewed. A command the answers do not make goes back to the
// form, which says why.
func (m *consoleModel) reviewSetup() tea.Cmd {
	s := m.settingUp
	if s.actionErr != nil {
		s.form = m.buildForm(s)
		return s.form.Init()
	}
	m.closeAct()
	m.actGen++
	ctx, stop := context.WithTimeout(m.ctx, consoleReview)
	a := &acting{gen: m.actGen, stage: actReviewing, stop: stop, read: true, setup: true,
		review: ConsoleReview{Action: s.action}}
	m.acting = a
	review, action, gen := m.act.Review, s.action, a.gen
	return func() tea.Msg {
		r, err := review(ctx, "", action)
		return reviewMsg{gen: gen, review: r, err: err}
	}
}

// reopenForm is the form again after a review closed or a command failed,
// with the answers as they were.
func (m *consoleModel) reopenForm() tea.Cmd {
	if m.settingUp == nil {
		return nil
	}
	return m.startForm()
}

// setupMade is the list read after a setup command finished: the console
// opens on the installation that was not listed before it (p4#7), with its
// commands, among them what is left to do. Of several new ones, made
// meanwhile by something else or listed late, the one the answers named.
// With none new, the selection stays.
func (m *consoleModel) setupMade() tea.Cmd {
	s := m.settingUp
	m.settingUp, m.setupKept = nil, nil
	outcome, ok := m.outcome, m.outcomeOK
	var cmds []tea.Cmd
	rows := slices.DeleteFunc(m.allRows(int(viewOverview)), func(r row) bool { return s.before[r.product] })
	if s.kind == SetupNew || s.kind == SetupJoin {
		if i := slices.IndexFunc(rows, func(r row) bool { return r.product == strings.TrimSpace(s.fields.product) }); i > 0 {
			rows[0] = rows[i]
		}
	} else if len(rows) > 1 {
		// An import's answers do not name what it makes: of several
		// new, none is guessed at.
		rows = nil
	}
	for _, r := range rows {
		cmds = append(cmds, m.selectProduct(r.product))
		// Shown, whatever the list was filtered to.
		delete(m.nav.filter, int(viewOverview))
		m.setView(viewOverview)
		l := m.nav.list(int(viewOverview))
		l.key, l.follow = r.key, true
		break
	}
	m.outcome, m.outcomeOK = outcome, ok
	if m.selected != "" {
		cmds = append(cmds, m.openAct())
		m.acting.onActions = true
	}
	return tea.Batch(cmds...)
}

// leaveSetup closes the setup, its answers kept, where there is an
// installation to show instead, and says whether it did.
func (m *consoleModel) leaveSetup() bool { return m.leaveSetupFor(viewOverview) }

// leaveSetupFor leaves it for a view: with no installation to show, only for
// morzer's, whose place is this machine's.
func (m *consoleModel) leaveSetupFor(v viewKind) bool {
	if v != viewMorzer && len(m.entries) == 0 && (m.settingUp != nil || m.canSetUp() && m.noInstallation()) {
		return false
	}
	if s := m.settingUp; s != nil {
		m.setupKept, m.settingUp = s, nil
	}
	return true
}

// setupTabs are the setup's tabs and the columns each takes from the main
// area's left, for a click.
func (m *consoleModel) setupTabs() (string, [][2]int) {
	s := m.settingUp
	p := m.palette
	line, x := "  ", 2
	var spans [][2]int
	for k := range setupKinds {
		name := fmt.Sprintf("%d %s", k+1, setupNames[k])
		if k > 0 {
			line, x = line+p.Border("   "), x+3
		}
		if k == s.kind {
			line += p.Accent(p.Bold(name))
		} else {
			line += p.Secondary(name)
		}
		spans = append(spans, [2]int{x, x + ui.Width(name)})
		x += ui.Width(name)
	}
	return line, spans
}

// setupClick is a click at x, y from the main area's corner: a tab chosen,
// its form left (row 22).
func (m *consoleModel) setupClick(x, y int) tea.Cmd {
	s := m.settingUp
	if y != 1 || m.acting != nil {
		return nil
	}
	_, spans := m.setupTabs()
	for k, span := range spans {
		if x >= span[0] && x < span[1] {
			s.kind, s.inForm = SetupKind(k), false
		}
	}
	return nil
}

// setupLines are the setup screen: the tabs, the step rail, and the form
// beside the command it builds and the checks.
func (m *consoleModel) setupLines(width int) []string {
	s := m.settingUp
	p, g := m.palette, m.g()
	tabs, _ := m.setupTabs()
	out := []string{"", tabs, "  " + m.rail(s), ""}
	if len(m.entries) == 0 {
		out[0] = "  " + p.Secondary("no installation on this machine yet")
	}

	var left []string
	if s.inForm {
		left = strings.Split(s.form.View(), "\n")
	} else {
		for _, l := range ui.Wrap(setupAbout[s.kind], m.formWidth()) {
			left = append(left, p.Text(l))
		}
		left = append(left, "", p.Secondary("Enter starts it. Nothing is written until you have reviewed"),
			p.Secondary("its --dry-run and answered y."))
	}
	right := m.setupSide(s)
	if width < consoleWide {
		for _, l := range left {
			out = append(out, "  "+l)
		}
		out = append(out, "")
		for _, l := range right {
			out = append(out, "  "+l)
		}
		return out
	}
	lw := m.formWidth() + 2
	for i := range max(len(left), len(right)) {
		var l, r string
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out = append(out, "  "+l+strings.Repeat(" ", max(1, lw-ui.Width(l)))+p.Border(g.v)+" "+r)
	}
	return out
}

// rail is the steps, the one being answered marked.
func (m *consoleModel) rail(s *setupState) string {
	p, g := m.palette, m.g()
	steps := setupRail(s.kind)
	at := -1
	switch {
	case m.acting != nil && m.acting.setup:
		at = len(steps) - 1
	case s.inForm:
		at = slices.Index(steps, setupStep[s.focus])
	}
	parts := make([]string, len(steps))
	for i, step := range steps {
		switch {
		case i == at:
			parts[i] = p.Accent(p.Bold(step))
		case i < at:
			parts[i] = p.Text(step)
		default:
			parts[i] = p.Secondary(step)
		}
	}
	return strings.Join(parts, p.Border(" "+g.crumb+" "))
}

// setupSide is the command the answers make and init's checks, by id.
func (m *consoleModel) setupSide(s *setupState) []string {
	p := m.palette
	w := max(20, m.mainWidth()-m.formWidth()-8)
	if m.mainWidth() < consoleWide {
		w = max(20, m.mainWidth()-4)
	}
	var out []string
	if s.failed != "" {
		for _, l := range ui.Wrap(clean(s.failed), w) {
			out = append(out, p.Fail(l))
		}
		out = append(out, "")
	}
	out = append(out, p.Bold("Command"))
	switch {
	case s.actionErr != nil:
		for _, l := range ui.Wrap(clean(s.actionErr.Error()), w) {
			out = append(out, p.Warn(l))
		}
	case s.action.Line != "":
		for _, l := range ui.Wrap(clean(s.action.Line), w) {
			out = append(out, p.Text(l))
		}
		if s.action.Sudo {
			out = append(out, p.Secondary("sudo asks for your password after the hand-over."))
		}
	default:
		out = append(out, p.Secondary("built as you answer"))
	}
	if s.kind != SetupNew && s.kind != SetupJoin {
		return out
	}
	head := p.Bold("Checks") + p.Secondary(" init runs first, read only")
	if s.checking && s.checks != nil {
		// Those below were read for answers since changed.
		head = p.Bold("Checks") + p.Secondary(" reading again"+m.g().more)
	}
	out = append(out, "", head)
	switch {
	case s.checksErr != nil:
		out = append(out, p.Warn(clean(s.checksErr.Error())))
	case s.checking && s.checks == nil:
		out = append(out, p.Secondary("reading"+m.g().more))
	case s.checks == nil:
		out = append(out, p.Secondary("run once a field is answered"))
	}
	sym := p.Symbols
	for _, c := range s.checks {
		mark := p.OK(sym.OK)
		switch c.Status {
		case events.CheckWarn:
			mark = p.Warn(sym.Warn)
		case events.CheckFail:
			mark = p.Fail(sym.Fail)
		}
		line := mark + " " + p.Text(clean(c.ID))
		if c.Message != "" {
			line += p.Secondary("  " + clean(c.Message))
		}
		out = append(out, ui.Truncate(line, w, m.g().more))
	}
	return out
}
