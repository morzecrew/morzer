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
		return []column{{title: "VERSION"}, {title: "STATE"}, {title: "ROOT", flex: true}}
	}
	// One row per installation (row 29). NEWEST FOUND is what this
	// console's update --check found.
	return []column{{title: "INSTALLATION"}, {title: "RUNS"}, {title: "STAGED"}, {title: "NEWEST FOUND"}, {title: "KEPT", flex: true}}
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
func (m *consoleModel) newerRelease(product string) (string, bool) {
	if s, ok := m.summaries().values[product]; ok && s.Staged != nil && m.summaries().errs[product] == nil {
		return s.Staged.Version.String(), true
	}
	entries, _ := m.installationReleases(product)
	i := slices.IndexFunc(entries, func(e ops.ReleaseEntry) bool { return e.Current })
	if i <= 0 {
		return "", false
	}
	return entries[0].Version.String(), true
}

// installationReleaseRows are one row per installation: what runs, what is
// staged, and the releases kept beside them (row 29).
func (m *consoleModel) installationReleaseRows() []row {
	p := m.palette
	var rows []row
	if m.reads.Manager != nil {
		// morzer first (row 34).
		rows = append(rows, m.managerRow())
	}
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
				staged, lvl = p.Accent(m.g().arrow+" "+v), min(lvl, levelUpdate)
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

// foundCell is NEWEST FOUND (row 29): what this console's last check of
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
		return p.Accent(m.g().arrow + " " + clean(c.latest.String()))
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
		return m.palette.Secondary("not checked for updates")
	}
	when := "checked " + ago(m.now().Sub(at))
	if c, ok := m.checkOf(m.selected); ok && c.err != "" {
		// Why it could not be: the list's NEWEST FOUND row is not drawn.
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
		return levelOK, "current"
	case e.Staged:
		return levelUpdate, "staged, ready"
	case e.Previous:
		return levelIdle, "previous"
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

func (m *consoleModel) releaseLines() []string {
	row, ok := m.currentRow(int(viewReleases))
	if !ok {
		return nil
	}
	p := m.palette
	if row.key == managerKey {
		return m.managerLines()
	}
	if m.selected == "" {
		entries, _ := m.installationReleases(row.product)
		lines := []string{p.Bold(clean(row.product))}
		for _, e := range entries {
			lvl, state := releaseState(e)
			lines = append(lines, m.symbol(lvl)+" "+p.Text(clean(e.Version.String()))+"  "+m.tone(lvl)(state))
		}
		if c, ok := m.checkOf(row.product); ok {
			// What NEWEST FOUND says in a word, whole.
			lines = append(lines, "", p.Secondary(clean(c.said())))
		}
		return append(lines, "", m.keyHint("enter", "open its releases"))
	}
	if v, ok := m.newestFound(row.product); ok && row.key == foundKey(row.product) {
		lines := []string{m.symbol(levelUpdate) + " " + p.Bold(clean(row.product)+" "+clean(v.String())),
			p.Secondary("state  ") + p.Accent("newest found, not on this machine")}
		if ch := m.channelOf(row.product); ch != "" {
			// Row 38: a download fetches what the channel points at,
			// which may be older than what the check found.
			lines = append(lines, "", m.keyHint("u", "download what "+clean(ch)+" points at"))
		}
		return lines
	}
	for _, r := range m.machineReleases() {
		if r.product+"/"+r.entry.Version.String() != row.key {
			continue
		}
		lvl, state := releaseState(r.entry)
		return []string{
			m.symbol(lvl) + " " + p.Bold(clean(r.product)+" "+clean(r.entry.Version.String())),
			p.Secondary("state  ") + m.tone(lvl)(state),
			p.Secondary("root   ") + p.Text(clean(r.entry.Root)),
		}
	}
	return nil
}
