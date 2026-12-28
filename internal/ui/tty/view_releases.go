package tty

import (
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// The Releases view spans the machine: each installation's releases, from its
// state (decision 7).

func (m *consoleModel) releaseColumns() []column {
	if m.selected != "" {
		return []column{{title: "Version", least: firstCol}, {title: "State", least: secondCol}, {title: "Where", flex: true}}
	}
	// One row per installation (spec 0085 row 29). Newest found is what
	// this console's update --check found.
	return []column{{title: "Name", least: firstCol}, {title: "Runs"}, {title: "Ready"}, {title: "Newest found"}, {title: "Kept", flex: true, right: true}}
}

// installationReleases is product's releases, newest first, as the machine
// read last had them.
func (m *consoleModel) installationReleases(product string) ([]ops.ReleaseEntry, bool) {
	all, _ := m.peek(panelKey{"", panelAllReleases}).value.(perInstallation[[]ops.ReleaseEntry])
	if all.errs[product] != nil {
		return nil, false
	}
	entries, ok := all.values[product]
	entries = slices.Clone(entries)
	slices.SortStableFunc(entries, func(a, b ops.ReleaseEntry) int { return b.Version.Compare(a.Version) })
	return entries, ok
}

// newerRelease is the release u updates product to (row 7): the one staged,
// or else the newest kept that is newer than the one that runs.
func (m *consoleModel) newerRelease(product string) (domain.Version, bool) {
	if s, ok := m.summaries().values[product]; ok && s.Staged != nil && m.summaries().errs[product] == nil {
		return s.Staged.Version, true
	}
	entries, _ := m.installationReleases(product)
	i := slices.IndexFunc(entries, func(e ops.ReleaseEntry) bool { return e.Current })
	if i <= 0 {
		return domain.Version{}, false
	}
	return entries[0].Version, true
}

// installationReleaseRows are one row per installation: what runs, what is
// staged, and the releases kept beside them (row 29).
func (m *consoleModel) installationReleaseRows() []row {
	p := m.palette
	var rows []row
	for _, e := range m.entries {
		entries, ok := m.installationReleases(e.Product)
		if !ok {
			continue
		}
		runs, staged, lvl := m.none(), m.none(), levelIdle
		var kept []string
		for _, r := range entries {
			v := clean(r.Version.String())
			switch {
			case r.Current:
				runs, lvl = p.Text(v), min(lvl, levelOK)
			case r.Staged:
				staged, lvl = p.Accent(v), min(lvl, levelUpdate)
			default:
				kept = append(kept, v)
			}
		}
		keptCell := m.none()
		if len(kept) > 0 {
			keptCell = p.Secondary(strings.Join(kept, ", "))
		}
		rows = append(rows, row{key: e.Product, product: e.Product, label: e.Product, level: lvl,
			cells: []string{p.Text(clean(e.Product)), runs, staged, m.foundCell(e.Product), keptCell}})
	}
	return rows
}

// foundCell is Newest found (spec 0085 row 29): what this console's last check of
// product found, "—" before one.
func (m *consoleModel) foundCell(product string) string {
	c, ok := m.checkOf(product)
	p := m.palette
	switch {
	case !ok:
		return m.none()
	case c.err != "":
		return p.Fail("cannot check")
	case c.available:
		return p.Accent(clean(c.latest.String()))
	case !c.followed:
		return p.Secondary("nothing newer")
	}
	return p.Secondary("up to date")
}

// newestFound is the release product's last check found, where it is not
// on this machine (§5.7).
func (m *consoleModel) newestFound(product string) (domain.Version, bool) {
	c, ok := m.checkOf(product)
	if !ok || !c.available {
		return domain.Version{}, false
	}
	// Not here only by a list that was read.
	entries, read := m.installationReleases(product)
	if !read || slices.ContainsFunc(entries, func(e ops.ReleaseEntry) bool { return e.Version.Equal(c.latest) }) {
		return domain.Version{}, false
	}
	return c.latest, true
}

// foundKey is the key of the newest found row: no release's, which are
// product/version.
func foundKey(product string) string { return product + "/found" }

// channelOf is the channel product follows, which a download fetches from
// (row 38): "" where none is, or its status is not read.
func (m *consoleModel) channelOf(product string) string {
	if st, ok := m.statusOf(product); ok && st.Following != nil && st.Following.Channel != "" {
		return domain.ChannelName(st.Following.Channel)
	}
	return ""
}

// checkedWhen is Releases' footer (§5.7): when this console last checked
// the installations in scope for updates.
func (m *consoleModel) checkedWhen() string {
	var at time.Time
	for product := range m.checks {
		if c, ok := m.checkOf(product); ok && (m.selected == "" || product == m.selected) && c.at.After(at) {
			at = c.at
		}
	}
	if at.IsZero() {
		return m.palette.Secondary("not checked")
	}
	when := "checked " + ago(m.now().Sub(at))
	if c, ok := m.checkOf(m.selected); ok && c.err != "" {
		// Why it could not be: the list's newest found row is not drawn.
		return m.palette.Fail(clean(c.said())) + m.palette.Secondary(", "+when)
	}
	return m.palette.Secondary(when)
}

type installedRelease struct {
	product string
	entry   ops.ReleaseEntry
}

func (m *consoleModel) machineReleases() []installedRelease {
	all, _ := m.peek(panelKey{"", panelAllReleases}).value.(perInstallation[[]ops.ReleaseEntry])
	var out []installedRelease
	for product, entries := range all.values {
		for _, e := range entries {
			out = append(out, installedRelease{product, e})
		}
	}
	slices.SortStableFunc(out, func(a, b installedRelease) int {
		if a.product != b.product {
			return strings.Compare(a.product, b.product)
		}
		return b.entry.Version.Compare(a.entry.Version)
	})
	return out
}

func releaseState(e ops.ReleaseEntry) (level, string) {
	switch {
	case e.Current:
		return levelOK, "runs now"
	case e.Staged:
		return levelUpdate, "ready"
	case e.Previous:
		return levelIdle, "before it"
	case e.Old:
		return levelIdle, "old"
	}
	return levelIdle, "kept"
}

func (m *consoleModel) releaseRows() []row {
	if m.selected == "" {
		return m.installationReleaseRows()
	}
	p := m.palette
	var rows []row
	if v, ok := m.newestFound(m.selected); ok {
		// Newest first (§5.7): what the check found, not here.
		rows = append(rows, row{key: foundKey(m.selected), product: m.selected, label: "newest found " + v.String(), level: levelUpdate,
			cells: []string{p.Text(clean(v.String())), p.Accent("newest found"), p.Secondary("not on this machine")}})
	}
	for _, r := range m.machineReleases() {
		if m.selected != "" && r.product != m.selected {
			// The scope's own (row 4).
			continue
		}
		lvl, state := releaseState(r.entry)
		v := r.entry.Version.String()
		cells := []string{p.Text(clean(v)), m.tone(lvl)(state), p.Secondary(clean(r.entry.Root))}
		if m.selected == "" {
			cells = append([]string{p.Text(clean(r.product))}, cells...)
		}
		rows = append(rows, row{key: r.product + "/" + v, product: r.product, label: r.product + " " + v, level: lvl, cells: cells})
	}
	return rows
}

func (m *consoleModel) releasesTable() ([]column, string, *observation) {
	empty := "none on this machine"
	if m.selected != "" {
		empty = "no release installed"
	}
	return m.releaseColumns(), empty, m.peek(panelKey{"", panelAllReleases})
}

// releaseLines are the title and the detail of a Releases row.
func (m *consoleModel) releaseLines(r row) (string, []string) {
	p := m.palette
	if m.selected == "" {
		entries, _ := m.installationReleases(r.product)
		lines := []string{""}
		for _, e := range entries {
			lvl, state := releaseState(e)
			lines = append(lines, m.fact(clean(e.Version.String()), m.tone(lvl)(state)))
		}
		if c, ok := m.checkOf(r.product); ok {
			// What Newest found says in a word, whole.
			lines = append(lines, "", p.Secondary(clean(c.said())))
		}
		if ch := m.channelOf(r.product); ch != "" {
			lines = append(lines, "", m.fact("Follows", p.Text(clean(ch))))
		}
		return clean(r.product), lines
	}
	if v, ok := m.newestFound(r.product); ok && r.key == foundKey(r.product) {
		lines := []string{p.Accent("out, and not on this machine")}
		if ch := m.channelOf(r.product); ch != "" {
			// Spec 0085 row 38: a download fetches what the channel points
			// at, which may be older than what the check found.
			lines = append(lines, "", m.fact("Follows", p.Text(clean(ch))), "", p.Text("A download fetches what "+clean(ch)+" points at now."))
		}
		return clean(v.String()), lines
	}
	for _, e := range m.machineReleases() {
		if e.product+"/"+e.entry.Version.String() != r.key {
			continue
		}
		lvl, state := releaseState(e.entry)
		lines := []string{m.tone(lvl)(state), ""}
		if e.entry.Old {
			lines = append([]string{p.Secondary("old: nothing needs it"), ""}, m.oldLines(r.product)...)
		}
		lines = append(lines, m.fact("Where", p.Text(clean(e.entry.Root))))
		if e.entry.Staged {
			if took, down, ok := m.updateCost(r.product); ok {
				lines = append(lines, "", m.fact("Takes", p.Text("about "+clock(took))))
				if down > 0 {
					lines = append(lines, m.fact("Down", p.Text("about "+clock(down))))
				}
			}
		}
		return clean(e.entry.Version.String()), lines
	}
	return clean(r.label), nil
}
