package tty

import (
	"encoding/json"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// What the console's update checks found (spec 0085 §5.7), kept by this
// console alone (row 29): NEWEST FOUND, and Releases' newest found row.

// checked is what the last update --check of one installation found.
type checked struct {
	at        time.Time
	latest    domain.Version
	available bool
	// err is why it found nothing: the check failed.
	err string
	// id is the installation it checked, where one was known.
	id string
}

// idOf is the installation known under product: its status's, else its
// summary's.
func (m *consoleModel) idOf(product string) string {
	if id := m.ids[product]; id != "" {
		return id
	}
	return m.summaries().values[product].InstallationID
}

// checkOf is product's last check, while the installation it checked is
// the one every read since names (§5.7): one replaced under the name, as a
// summary or a status says, starts unchecked.
func (m *consoleModel) checkOf(product string) (checked, bool) {
	c, ok := m.checks[product]
	if !ok || c.id == "" {
		return c, ok
	}
	for _, id := range []string{m.ids[product], m.summaries().values[product].InstallationID} {
		if id != "" && id != c.id {
			return checked{}, false
		}
	}
	return c, true
}

// said is the check's finding as the panel and the lists say it.
func (c checked) said() string {
	switch {
	case c.err != "":
		return "cannot check: " + c.err
	case c.available:
		return "newest found: " + c.latest.String()
	}
	return "up to date"
}

func isCheck(a ConsoleAction) bool {
	return len(a.Args) == 2 && a.Args[0] == "update" && a.Args[1] == "--check"
}

func isStage(a ConsoleAction) bool {
	return len(a.Args) == 2 && a.Args[0] == "update" && a.Args[1] == "--stage"
}

// found is what a check or a download that ended found, from its envelope's
// data: what its panel ends with (row 33), and, for a check, what NEWEST
// FOUND shows from now on.
func (m *consoleModel) found(r *running, data json.RawMessage) {
	switch {
	case isCheck(r.action):
		c := checked{at: m.now()}
		var res ops.UpdateCheckResult
		switch {
		case !r.ok && r.failure != nil:
			c.err = oneLine(r.failure.Message)
		case !r.ok:
			c.err = "it failed"
		case json.Unmarshal(data, &res) != nil:
			c.err = "its result could not be read"
		default:
			c.latest, c.available = res.Latest, res.Available
		}
		if m.checks == nil {
			m.checks = map[string]checked{}
		}
		c.id = r.id
		m.checks[r.product] = c
		if r.ok {
			r.found = c.said()
		}
	case isSelfUpdate(r.action) && r.ok:
		m.selfUpdated(r, data)
	case unjournaled(r.action.Args) == "verify" && r.ok:
		// Row 41: one step, then its result.
		r.found = "verified " + r.action.Backup
	case isStage(r.action) && r.ok:
		var res ops.FollowChannelResult
		if json.Unmarshal(data, &res) != nil {
			return
		}
		switch c := res.Candidate; {
		case !res.Moved:
			r.found = "up to date"
		case c.IsStaged():
			r.found = "staged " + c.Version.String()
		case c.Refused != "":
			r.found = "refused: " + oneLine(c.Refused)
		}
	}
}

// checkEvery is c with every installation chosen (row 29): update --check
// for each with a release, one after another in the inventory's order.
func (m *consoleModel) checkEvery() tea.Cmd {
	if label, ok := m.going(); ok {
		m.outcome, m.outcomeOK = "one at a time: "+label, false
		return nil
	}
	m.toCheck = m.checkable()
	return m.checkNext()
}

// checkable are the installations c checks with every one chosen: each a
// summary has read with a release, in the inventory's order.
func (m *consoleModel) checkable() []string {
	var out []string
	for _, e := range m.entries {
		if s, ok := m.summaries().values[e.Product]; ok && s.Current != nil {
			out = append(out, e.Product)
		}
	}
	return out
}

// checkNext checks the next installation c has still to check.
func (m *consoleModel) checkNext() tea.Cmd {
	if len(m.toCheck) == 0 {
		return nil
	}
	product := m.toCheck[0]
	m.toCheck = m.toCheck[1:]
	cmd := m.reviewOf(product, "check for updates", argsAre("update", "--check"))
	if a := m.acting; a != nil && a.product == product {
		a.queued = true
	}
	return cmd
}
