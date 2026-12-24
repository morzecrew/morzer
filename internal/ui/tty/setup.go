package tty

import (
	"context"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// The setup (spec 0086 row 24): its questions and the answers so far are the list,
// with the command they build and init's read-only checks under them. The question at
// hand is open in its row (spec 0087 row 22), and the detail is what it asks. The answers are kept in memory and never written.
// The command is reviewed with its own --dry-run and handed the terminal (spec 0085
// row 42): the console itself writes nothing.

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

// SetupRelease is what a local bundle declares that the setup offers.
type SetupRelease struct {
	Profiles, Runtimes []string
}

// SetupKind is what a setup makes: the answer to its first question.
type SetupKind int

const (
	SetupNew SetupKind = iota
	SetupExport
	SetupBackup
	SetupJoin
	setupKinds
)

var setupNames = [setupKinds]string{"A new installation", "Rebuild from an export", "Rebuild from a backup", "Join a fleet"}

var setupAbout = [setupKinds]string{
	"`morzer init`, of a release",
	"`installation import`, from the file `installation export` wrote",
	"`installation import --from-backup`, from a backup that carries it",
	"`morzer init`, publishing its row to the fleet's repository",
}

// SetupAnswers are the setup's answers.
type SetupAnswers struct {
	Kind SetupKind
	// Init is init's options, for New and Join.
	Init ops.InitOptions
	// A rebuild's: the export, or the backup by id ("" the newest that
	// carries the installation), on this machine or on Target.
	Export, Identity, Backup, Target, CredentialsFile string
}

// setupFields are the answers as typed or chosen; kind is one of setupNames.
type setupFields struct {
	kind                                                             string
	release, product, profile, runtime, domains, recovery, recipient string
	syncTarget, syncRecipient                                        string
	export, identity, backup, target, credentials                    string
}

func (f *setupFields) answers() SetupAnswers {
	trim := strings.TrimSpace
	kind := SetupKind(max(0, slices.Index(setupNames[:], f.kind)))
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

// setupState is the setup, kept while the console runs: what was answered is there
// when its place is chosen again, until its command has made an installation.
type setupState struct {
	fields setupFields
	// done are the questions answered, by key: one changed since is not.
	done map[string]bool
	// input edits the answer of the question named inputFor, and why is what is
	// wrong with the one named whyFor.
	input       textinput.Model
	inputFor    string
	why, whyFor string
	release     SetupRelease
	releaseFor  string
	reading     bool // the release named releaseFor
	runtimes    []ops.RuntimeFound
	checks      []events.CheckResult
	checksErr   error
	checkedFor  string
	checking    bool
	action      ConsoleAction
	actionErr   error
}

// setupRun is a command of the setup's given the terminal: the installations listed
// then, and the answers it was made of, which may be changed since. finished, the
// console opens on the installation it made once the list is read again.
type setupRun struct {
	before   map[string]bool
	fields   setupFields
	finished bool
}

func newSetup() *setupState {
	return &setupState{done: map[string]bool{}, fields: setupFields{kind: setupNames[SetupNew], recovery: "key"}}
}

type setupRuntimesMsg struct {
	runtimes []ops.RuntimeFound
}

type setupReleaseMsg struct {
	release string
	read    SetupRelease
}

type setupChecksMsg struct {
	key     string
	results []events.CheckResult
	err     error
}

// question is one of the setup's, a row of its list. One with options is answered by
// choosing one, on its button; any other is typed. needs names what must be typed. One
// that waits is neither yet: which it is stands in the release still read.
// hint is said in its row, and about beside it.
type question struct {
	key, name, hint, about string
	value                  *string
	needs                  string
	options                []option
	waits                  bool
}

// typed says a question is answered in a field.
func (q question) typed() bool { return len(q.options) == 0 && !q.waits }

type option struct{ value, label, says string }

// questions are those of the kind of setup chosen, for the answers so far. None is a
// secret and none makes a key (decision 3): a recovery key is a public one the
// operator has, a file is named by its path, and trust in a release's key is init's
// own question (decision 17).
func (m *consoleModel) questions() []question {
	s := m.settingUp
	f := &s.fields
	how := question{key: "kind", name: "How", value: &f.kind, about: "Nothing is written until you have reviewed its dry run."}
	for k, name := range setupNames {
		how.options = append(how.options, option{name, name, setupAbout[k]})
	}
	out := []question{how}
	kind := f.answers().Kind
	switch kind {
	case SetupNew, SetupJoin:
		profile := question{key: "profile", name: "Profile", value: &f.profile, hint: "empty for none",
			about: "The deployment profile it is started with. The release is not a bundle on this machine, so its profiles are not listed."}
		switch {
		case s.reading:
			profile.hint, profile.waits = "reading the release"+m.g().more, true
			profile.about = "The deployment profile it is started with, of those the release has."
		case len(s.release.Profiles) > 0:
			profile.hint, profile.options = "", []option{{"", "None", ""}}
			profile.about = "The deployment profile it is started with, of those the release has."
			for _, p := range s.release.Profiles {
				profile.options = append(profile.options, option{value: p, label: p})
			}
		}
		out = append(out,
			question{key: "release", name: "Release", value: &f.release, needs: "a release", hint: "a bundle's path, or a registry reference",
				about: "What is installed. A bundle on this machine is read for the profiles and the runtimes it has. A reference is fetched by init."},
			question{key: "product", name: "Name", value: &f.product, needs: "a name", hint: "its name on this machine",
				about: "Each command names it with --product. Its files stand under it."},
			profile,
			question{key: "runtime", name: "Runs with", value: &f.runtime, options: m.runtimeOptions(),
				about: "Where the services run. Found: this machine has every tool it needs."},
			question{key: "domains", name: "Domains", value: &f.domains, hint: "comma-separated, empty for none",
				about: "The names it is served under, the main one first. `installation.domains` in Config changes them later."},
			question{key: "recovery", name: "Recovery key", value: &f.recovery,
				options: []option{{value: "key", label: "I have its public key", says: "it recovers the secrets if this machine is lost"},
					{value: "none", label: "Go without one", says: "losing this machine then loses its secrets"}},
				about: "A public age key whose private half you keep off this machine, to recover the secrets with. " +
					"To make one, in another terminal, ideally on another machine: " +
					"morzer secret recipients generate-recovery-key <path>. With none, losing this machine loses its secrets."},
		)
		if f.recovery == "key" {
			out = append(out, question{key: "recipient", name: "Public key", value: &f.recipient, needs: "the public key", hint: "it starts with age1",
				about: "The recovery key's public half. The console asks for no private one."})
		}
		if kind == SetupJoin {
			out = append(out,
				question{key: "sync-target", name: "Fleet repository", value: &f.syncTarget, needs: "the repository", hint: "where the fleet publishes",
					about: "The repository the fleet's rows are published to. The authority's signing keys are not set here: type " +
						"morzer config set sync.authority=<its public keys> once the installation exists."},
				question{key: "sync-recipient", name: "Sync recipient", value: &f.syncRecipient, hint: "empty for none",
					about: "The authority's age recipient, which what this machine publishes of itself is encrypted to."})
		}
	case SetupExport:
		out = append(out,
			question{key: "export", name: "Export", value: &f.export, needs: "the export", hint: "its path", about: "The file `installation export` wrote."},
			question{key: "identity", name: "Recovery identity", value: &f.identity, needs: "the identity's file", hint: "its path",
				about: "The private age identity's file, which decrypts it. Its path: the console does not read it."})
	case SetupBackup:
		out = append(out,
			question{key: "identity", name: "Recovery identity", value: &f.identity, needs: "the identity's file", hint: "its path",
				about: "The private age identity's file, which decrypts the backup. Its path: the console does not read it."},
			question{key: "backup", name: "Backup", value: &f.backup, hint: "its id, empty for the newest",
				about: "The backup it is rebuilt from: the newest that carries the installation, where none is named."},
			question{key: "target", name: "Target", value: &f.target, hint: "empty where it is on this machine",
				about: "Where the backup is, if not on this machine."},
			question{key: "credentials", name: "Credentials file", value: &f.credentials, hint: "its path, empty for none",
				about: "For the target, where the store that held them is gone."})
	}
	return out
}

// runtimeOptions are the release's runtimes, or with none read every one this
// manager drives, each marked found or not on this machine.
func (m *consoleModel) runtimeOptions() []option {
	s := m.settingUp
	names := s.release.Runtimes
	// A local bundle names its runtimes, and the command always carries
	// the one chosen (§5.6). Unread, init picks the one the release names.
	var out []option
	if len(names) == 0 {
		out = append(out, option{label: "As the release names it"})
		for _, r := range s.runtimes {
			names = append(names, r.Name)
		}
	}
	for _, n := range names {
		o := option{value: n, label: n}
		if i := slices.IndexFunc(s.runtimes, func(r ops.RuntimeFound) bool { return r.Name == n }); i >= 0 {
			if o.says = "found"; !s.runtimes[i].Found {
				o.says = "not found: " + s.runtimes[i].Problem
			}
		}
		out = append(out, o)
	}
	return out
}

// chooseRuntime keeps the runtime the operator chose, where it is still offered;
// else it is the first found on this machine, or the first.
func (m *consoleModel) chooseRuntime() {
	s, opts := m.settingUp, m.runtimeOptions()
	if s.done["runtime"] && slices.ContainsFunc(opts, func(o option) bool { return o.value == s.fields.runtime }) {
		return
	}
	delete(s.done, "runtime")
	s.fields.runtime = opts[max(0, slices.IndexFunc(opts, func(o option) bool { return o.says == "found" }))].value
}

// answer is a question's as its row says it.
func (q question) answer() string {
	for _, o := range q.options {
		if o.value == *q.value {
			return o.label
		}
	}
	if v := strings.TrimSpace(*q.value); v != "" {
		return v
	}
	return "None"
}

// canSetUp is whether the console offers setup: not under --config, and only
// where it can hand a command over.
func (m *consoleModel) canSetUp() bool {
	return m.setup.Action != nil && m.act.Review != nil && m.act.HandOver != nil
}

// setupTitle is what the setup is called, on a machine with an installation or none.
func (m *consoleModel) setupTitle() string {
	if m.noInstallation() {
		return "Set up an installation"
	}
	return "Set up another"
}

// openSetup shows the setup, the light on the question it was left at, and reads the
// runtimes.
func (m *consoleModel) openSetup() tea.Cmd {
	if !m.canSetUp() {
		return nil
	}
	m.closeAct()
	m.nav.help, m.nav.crumbs = false, nil
	m.setView(viewSetup)
	m.toQuestion(m.question().key)
	if m.setup.Runtimes == nil {
		return nil
	}
	read := m.setup.Runtimes
	ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
	return func() tea.Msg {
		defer stop()
		found, _ := read(ctx)
		return setupRuntimesMsg{runtimes: found}
	}
}

// question is the one at hand: the list's row.
func (m *consoleModel) question() question {
	qs := m.questions()
	r, _ := m.currentRow(int(viewSetup))
	return qs[max(0, slices.IndexFunc(qs, func(q question) bool { return q.key == r.key }))]
}

// toQuestion goes to a question, the light on its answer so far.
func (m *consoleModel) toQuestion(key string) {
	delete(m.nav.filter, int(viewSetup))
	m.goRow(int(viewSetup), key)
	m.nav.focus, m.nav.button = panePreview, m.answerAt()
}

// answerAt is the button of the question at hand's answer: a typed one's is Next.
func (m *consoleModel) answerAt() int {
	q := m.question()
	return max(0, slices.IndexFunc(q.options, func(o option) bool { return o.value == *q.value }))
}

// answering says the setup's question at hand is open in its row.
func (m *consoleModel) answering() bool {
	return m.nav.view == viewSetup && m.nav.focus == panePreview && m.scene() == sceneNone && m.held() == nil &&
		m.nav.input == inputNone
}

// typing says the keys are typed into the open row: a question's, which while it waits
// for a read takes them for nothing, so what is typed on ahead is not taken for the
// console's; or a value's.
func (m *consoleModel) typing() bool {
	if !m.fits() {
		return false
	}
	if v, ok := m.edited(); ok && m.scene() == sceneValue {
		return m.held() == nil && len(v.choices()) == 0
	}
	return m.answering() && len(m.question().options) == 0
}

// typeIn is a key or a paste while something is typed in its row.
func (m *consoleModel) typeIn(msg tea.Msg) tea.Cmd {
	if m.scene() == sceneValue {
		return m.valueType(msg)
	}
	return m.setupType(msg)
}

// openQuestionRow is the question at hand, as its row draws it.
func (m *consoleModel) openQuestionRow() (openRow, bool) {
	s, q := m.settingUp, m.question()
	o := openRow{key: q.key, name: q.name, typed: q.typed(), says: q.hint, buttons: m.setupButtons(), lit: m.litButton()}
	if o.typed {
		in := m.inputOf(q)
		o.field, o.at = in.Value(), in.Position()
	} else if s.done[q.key] {
		o.value = clean(q.answer())
	}
	if at := o.lit; at >= 0 && at < len(q.options) && q.options[at].says != "" {
		// What the choice lit is, which a short terminal has no detail to say.
		o.says = q.options[at].says
	}
	if s.why != "" && s.whyFor == q.key {
		o.says, o.wrong = s.why, true
	}
	return o, true
}

// inputOf is the field of a typed question, its cursor where it was left.
func (m *consoleModel) inputOf(q question) textinput.Model {
	in := m.settingUp.input
	if m.settingUp.inputFor != q.key || in.Value() != *q.value {
		in = textinput.New()
		in.SetValue(*q.value)
		in.CursorEnd()
		in.Focus()
	}
	return in
}

// setupType is a key or a paste in the question at hand's field: every letter is
// typed, enter presses the lit button, tab goes on and shift+tab goes back.
func (m *consoleModel) setupType(msg tea.Msg) tea.Cmd {
	s, q := m.settingUp, m.question()
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k := k.String(); k {
		case "enter", "esc", "up", "down", "pgup", "pgdown", "ctrl+c", "ctrl+p", "shift+tab":
			return m.key(k)
		case "tab":
			return m.enter()
		}
	}
	if q.waits {
		return nil
	}
	in, cmd := m.inputOf(q).Update(msg)
	s.input, s.inputFor = in, q.key
	if in.Value() != *q.value {
		*q.value, s.why = in.Value(), ""
		delete(s.done, q.key)
		m.setupLine()
	}
	return cmd
}

// setupLine builds the command again for the answers.
func (m *consoleModel) setupLine() SetupAnswers {
	s := m.settingUp
	answers := s.fields.answers()
	s.action, s.actionErr = m.setup.Action(answers)
	return answers
}

// answered goes on from a question: to the next one not answered yet, or with none
// left to the review. An answer the command cannot be built with says why.
func (m *consoleModel) answered(q question) tea.Cmd {
	s := m.settingUp
	s.why, s.whyFor = "", q.key
	if q.needs != "" && strings.TrimSpace(*q.value) == "" {
		s.why = q.needs + " is needed"
		return nil
	}
	answers := m.setupLine()
	if s.actionErr != nil {
		s.why = oneLine(s.actionErr.Error())
		return nil
	}
	s.done[q.key] = true
	read := m.setupReads(answers)
	if next := m.unanswered(q.key); next != "" {
		m.toQuestion(next)
		return read
	}
	return tea.Batch(read, m.reviewSetup())
}

// unanswered is the first question after key not answered yet, from the top again
// after the last; "" where the rest are.
func (m *consoleModel) unanswered(key string) string {
	qs := m.questions()
	at := slices.IndexFunc(qs, func(q question) bool { return q.key == key })
	for i := range qs {
		if q := qs[(at+1+i)%len(qs)]; q.key != key && !m.settingUp.done[q.key] {
			return q.key
		}
	}
	return ""
}

// questionBefore goes to the question before the one at hand.
func (m *consoleModel) questionBefore() tea.Cmd {
	qs, key := m.questions(), m.question().key
	if at := slices.IndexFunc(qs, func(q question) bool { return q.key == key }); at > 0 {
		m.toQuestion(qs[at-1].key)
	}
	return nil
}

// setupReads reads the release and runs the checks again for answers that
// changed what they read.
func (m *consoleModel) setupReads(answers SetupAnswers) tea.Cmd {
	s := m.settingUp
	if answers.Kind != SetupNew && answers.Kind != SetupJoin {
		return nil
	}
	var cmds []tea.Cmd
	base := m.ctx
	if r := answers.Init.ReleasePath; r != s.releaseFor && m.setup.Release != nil {
		s.releaseFor, s.reading = r, true
		read := m.setup.Release
		cmds = append(cmds, func() tea.Msg {
			ctx, stop := context.WithTimeout(base, consoleTimeout)
			defer stop()
			got, _ := read(ctx, r)
			return setupReleaseMsg{release: r, read: got}
		})
	}
	if key := answers.Init.ReleasePath + "\x00" + answers.Init.Runtime; key != s.checkedFor && m.setup.Checks != nil {
		s.checkedFor, s.checking = key, true
		check := m.setup.Checks
		cmds = append(cmds, func() tea.Msg {
			ctx, stop := context.WithTimeout(base, consoleTimeout)
			defer stop()
			results, err := check(ctx, answers)
			return setupChecksMsg{key: key, results: results, err: err}
		})
	}
	return tea.Batch(cmds...)
}

// setupUpdate lands a setup read. A question that waited for it is asked now.
func (m *consoleModel) setupUpdate(msg tea.Msg) tea.Cmd {
	s := m.settingUp
	waited := ""
	if q := m.question(); q.waits && m.nav.view == viewSetup && m.nav.focus == panePreview {
		waited = q.key
	}
	switch msg := msg.(type) {
	case setupRuntimesMsg:
		s.runtimes = msg.runtimes
	case setupReleaseMsg:
		if msg.release != s.releaseFor {
			return nil
		}
		s.release, s.reading = msg.read, false
		if p := s.fields.profile; p != "" && len(s.release.Profiles) > 0 && !slices.Contains(s.release.Profiles, p) {
			// Not this release's: asked again.
			s.fields.profile = ""
			delete(s.done, "profile")
		}
	case setupChecksMsg:
		if msg.key == s.checkedFor {
			s.checks, s.checksErr, s.checking = msg.results, msg.err, false
		}
		return nil
	}
	m.chooseRuntime()
	if waited != "" {
		m.toQuestion(waited)
	}
	if s.action.Line == "" && s.actionErr == nil {
		// Nothing answered yet: there is no command to build again.
		return nil
	}
	return m.setupReads(m.setupLine())
}

// reviewSetup is every question answered: its command's review, as the palette's
// commands are reviewed.
func (m *consoleModel) reviewSetup() tea.Cmd {
	m.closeAct()
	m.actGen++
	ctx, stop := context.WithTimeout(m.ctx, consoleReview)
	action := m.settingUp.action
	a := &acting{gen: m.actGen, stage: actReviewing, stop: stop, read: true, setup: true,
		review: ConsoleReview{Action: action}}
	m.acting = a
	review, gen := m.act.Review, a.gen
	return func() tea.Msg {
		r, err := review(ctx, "", action)
		return reviewMsg{gen: gen, review: r, err: err}
	}
}

// setupMade is the list read after a setup command finished: the console
// opens on the installation the answers named, or for an import, whose answers
// name none, the one that was not listed before it (p4#7), with its commands,
// among them what is left to do. One named and not listed was not made: the
// setup stays. Of several new after an import none is guessed at, and the
// selection stays. Where the operator has gone on to something
// else meanwhile, or changed the answers, that is left as it is, and what was made is
// among the places.
func (m *consoleModel) setupMade() tea.Cmd {
	made := m.madeBy
	m.madeBy = nil
	if len(m.entries) == 0 {
		return nil
	}
	rows := m.allRows(int(viewOverview))
	if kind := made.fields.answers().Kind; kind == SetupNew || kind == SetupJoin {
		named := strings.TrimSpace(made.fields.product)
		rows = slices.DeleteFunc(rows, func(r row) bool { return r.product != named })
		if len(rows) == 0 {
			return nil
		}
	} else if rows = slices.DeleteFunc(rows, func(r row) bool { return made.before[r.product] }); len(rows) > 1 {
		rows = nil
	}
	draft := m.settingUp.fields == made.fields
	if draft {
		m.settingUp = newSetup()
		delete(m.nav.lists, int(viewSetup))
	}
	if !draft || m.nav.view != viewSetup || m.scene() != sceneNone || m.nav.input != inputNone {
		return nil
	}
	outcome, ok := m.outcome, m.outcomeOK
	var cmds []tea.Cmd
	m.setView(viewOverview)
	if len(rows) > 0 {
		r := rows[0]
		cmds = append(cmds, m.selectProduct(r.product))
		// Shown, whatever the list was filtered to.
		delete(m.nav.filter, int(viewOverview))
		l := m.nav.list(int(viewOverview))
		l.key, l.follow = r.key, true
		cmds = append(cmds, m.openAct())
		m.acting.onActions = true
	}
	m.outcome, m.outcomeOK = outcome, ok
	return tea.Batch(cmds...)
}

// mayShow says a view has something to show: with no installation, only the setup,
// which is then the console, and morzer's own place.
func (m *consoleModel) mayShow(v viewKind) bool {
	return scopeless(v) || !m.noInstallation() || !m.canSetUp()
}

// setupRows are the questions, each with its answer once it is given.
func (m *consoleModel) setupRows() []row {
	p := m.palette
	var out []row
	for _, q := range m.questions() {
		r := row{key: q.key, label: q.name, level: levelIdle, cells: []string{p.Text(q.name), ""}}
		switch {
		case m.settingUp.done[q.key]:
			r.level, r.cells[1] = levelOK, p.Text(clean(q.answer()))
		case q.typed():
			// Typed, and not gone on from.
			r.cells[1] = p.Secondary(clean(*q.value))
		}
		out = append(out, r)
	}
	return out
}

// setupLeft is how many questions are left, as the list's title says it.
func (m *consoleModel) setupLeft() string {
	qs := m.questions()
	left := 0
	for _, q := range qs {
		if !m.settingUp.done[q.key] {
			left++
		}
	}
	return countOf(left, len(qs)) + " left"
}

// setupDetail is what the question at hand asks, and what each of its options is.
func (m *consoleModel) setupDetail(width int) (title, right string, lines []string) {
	p, q := m.palette, m.question()
	about, more, _ := strings.Cut(q.about, ". ")
	if more != "" {
		about += "."
	}
	lines = append(lines, p.Secondary(about))
	if more != "" {
		lines = append(lines, "", p.Text(more))
	}
	label, says := 0, 0
	for _, o := range q.options {
		label, says = max(label, ui.Width(clean(o.label))), max(says, ui.Width(clean(o.says)))
	}
	if says > 0 {
		lines = append(lines, "")
		for _, o := range q.options {
			name := clean(o.label)
			if label+2+says <= width {
				lines = append(lines, p.Text(name)+strings.Repeat(" ", label+2-ui.Width(name))+p.Secondary(clean(o.says)))
				continue
			}
			lines = append(lines, p.Text(name))
			if o.says == "" {
				continue
			}
			for _, l := range ui.Wrap(clean(o.says), width-2) {
				lines = append(lines, "  "+p.Secondary(l))
			}
		}
	}
	return q.name, "", lines
}

// setupButtons are the question at hand's: its options, or Next, and Back.
func (m *consoleModel) setupButtons() []button {
	q := m.question()
	if q.waits {
		return nil
	}
	var out []button
	for _, o := range q.options {
		out = append(out, button{label: o.label, press: func() tea.Cmd {
			*q.value = o.value
			return m.answered(q)
		}})
	}
	if q.typed() {
		next := "Next"
		if m.unanswered(q.key) == "" {
			next = "Review"
		}
		out = append(out, button{label: next, press: func() tea.Cmd { return m.answered(q) }})
	}
	if q.key != m.questions()[0].key {
		back := button{label: "Back", press: m.questionBefore}
		if q.typed() {
			back.key = "shift+tab"
		}
		out = append(out, back)
	}
	return out
}

// setupUnder is what stands under the questions, for height rows: the command the
// answers make, and init's checks, what failed first.
func (m *consoleModel) setupUnder(width, height int) []string {
	s, p := m.settingUp, m.palette
	out := []string{"", p.Secondary("What it will run")}
	say := func(tone func(string) string, text string) {
		for _, l := range ui.Wrap(clean(text), width) {
			out = append(out, tone(l))
		}
	}
	switch {
	case s.actionErr != nil:
		say(p.Warn, s.actionErr.Error())
	case s.action.Line != "":
		say(p.Text, "$ "+s.action.Line)
		if s.action.Sudo {
			say(p.Secondary, "sudo asks for your password after the hand-over.")
		}
	default:
		say(p.Secondary, "built as you answer")
	}
	k := s.fields.answers().Kind
	checks := s.checkedFor != "" && (k == SetupNew || k == SetupJoin)
	if checks && len(out)+4 > height || len(out) > height {
		// No room for a check and how many more there are: a row for each.
		short := []string{ui.Truncate(strings.Join(out[2:], " "), width, m.g().more)}
		if checks {
			short = append(short, m.checksShort())
		}
		return short
	}
	if !checks {
		return out
	}
	head := "What init checks first"
	switch {
	case s.checking && s.checks != nil:
		// Those below were read for answers since changed.
		head += ": reading again" + m.g().more
	case s.checking:
		head += ": reading" + m.g().more
	}
	out = append(out, "", p.Secondary(head))
	if s.checksErr != nil {
		say(p.Warn, s.checksErr.Error())
		return out[:min(len(out), height)]
	}
	var lines []string
	for _, want := range []events.CheckStatus{events.CheckFail, events.CheckWarn, events.CheckOK} {
		for _, c := range s.checks {
			if c.Status != want {
				continue
			}
			mark := map[events.CheckStatus]string{events.CheckFail: p.Fail(p.Symbols.Fail), events.CheckWarn: p.Warn(p.Symbols.Warn), events.CheckOK: p.Secondary(p.Symbols.OK)}[want]
			lines = append(lines, ui.Truncate(mark+"  "+p.Text(clean(c.ID))+"  "+p.Secondary(clean(oneLine(c.Message))), width, m.g().more))
		}
	}
	if room := height - len(out); len(lines) > room {
		lines = append(lines[:room-1], p.Secondary(pluralise(len(lines)-room+1, "more check", "more checks")))
	}
	return append(out, lines...)
}

// checksShort is how init's checks ended, on one row.
func (m *consoleModel) checksShort() string {
	s, p := m.settingUp, m.palette
	switch {
	case s.checksErr != nil:
		return p.Warn("init's checks: " + clean(oneLine(s.checksErr.Error())))
	case s.checks == nil || s.checking:
		return p.Secondary("init's checks: reading" + m.g().more)
	}
	n := map[events.CheckStatus]int{}
	for _, c := range s.checks {
		n[c.Status]++
	}
	return p.Secondary("init's checks: ") + m.checkCounts(n[events.CheckFail], n[events.CheckWarn], n[events.CheckOK])
}
