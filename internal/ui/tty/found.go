package tty

import (
	"encoding/json"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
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
	// ref is where it looked, and followed says the installation follows a channel:
	// one that follows none is up to date with nothing.
	ref      string
	followed bool
}

// checkOf is product's last check, while the installation it checked is
// the one every read since names (§5.7): one replaced under the name, as a
// summary or a status says, starts unchecked.
func (m *consoleModel) checkOf(product string) (checked, bool) {
	c, ok := m.checks[product]
	if id := m.ids[product]; ok && c.id != "" && id != "" && id != c.id {
		return checked{}, false
	}
	return c, ok
}

// newestIs begins what a check that found a release says.
const newestIs = "newest found: "

// said is the check's finding as the panel and the lists say it.
func (c checked) said() string {
	switch {
	case c.err != "":
		return "cannot check: " + c.err
	case c.available:
		return newestIs + c.latest.String()
	case !c.followed:
		return "nothing newer found"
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
		c := checked{at: m.now(), followed: m.channelOf(r.product) != ""}
		var res ops.UpdateCheckResult
		switch {
		case !r.ok && r.failure != nil:
			c.err = oneLine(r.failure.Message)
		case !r.ok:
			c.err = "it failed"
		case json.Unmarshal(data, &res) != nil:
			c.err = "its result could not be read"
		default:
			c.latest, c.available, c.ref = res.Latest, res.Available, ports.RedactRefCredentials(res.Ref)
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
	case isPrune(r.action) && r.ok:
		r.pruned(data)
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
			// A timer may have staged what it points at, which the row says.
			r.found = "nothing new to download"
		case c.IsStaged():
			r.found, r.staged = "staged "+c.Version.String(), c.Version.String()
		case c.Refused != "":
			r.ok, r.failure = false, &domain.Error{Message: "refused: " + oneLine(c.Refused)}
		}
	}
}

// checkEvery is c with every installation chosen (row 29): update --check
// for each with a release, one after another in the inventory's order.
func (m *consoleModel) checkEvery() tea.Cmd {
	if m.oneAtATime() {
		return nil
	}
	if len(m.toCheck) > 0 || m.acting != nil {
		m.outcome, m.outcomeOK = oneAtATime+"check for updates", false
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

// checkNext checks the next installation c has still to check, once no command goes
// and nothing is open: a tick asks again.
func (m *consoleModel) checkNext() tea.Cmd {
	if _, going := m.going(); going || len(m.toCheck) == 0 || m.acting != nil {
		return nil
	}
	product := m.toCheck[0]
	m.toCheck = m.toCheck[1:]
	cmd := m.reviewOf(product, "check for updates", argsAre("update", "--check"))
	if a := m.acting; a != nil && a.product == product {
		// On its row in Releases, wherever the operator is by now.
		a.queued, a.from, a.on = true, place{view: viewReleases}, product
	}
	return cmd
}

// endRound ends a check of every installation at the one that could not start: its
// row says why, and a line wherever the operator is, and the rest wait for c.
func (m *consoleModel) endRound(why string) {
	a := m.acting
	if m.checks == nil {
		m.checks = map[string]checked{}
	}
	m.checks[a.product] = checked{at: m.now(), err: why, id: m.ids[a.product]}
	m.outcome, m.outcomeOK = "cannot check "+a.product+": "+why, false
	m.closeAct()
	m.toCheck = nil
}
