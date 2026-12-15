package tty

import (
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// The Releases view spans the machine: each installation's releases, from its
// state (decision 7).

func (m *consoleModel) releaseColumns() []column {
	if m.selected != "" {
		return []column{{title: "VERSION"}, {title: "STATE"}, {title: "ROOT", flex: true}}
	}
	// One row per installation (row 29). NEWEST FOUND is what update
	// --check found, which joins in P4: until then, none.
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
			cells: []string{p.Text(clean(e.Product)), runs, staged, m.none(), keptCell}})
	}
	return rows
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
	if m.selected == "" {
		entries, _ := m.installationReleases(row.product)
		lines := []string{p.Bold(clean(row.product))}
		for _, e := range entries {
			lvl, state := releaseState(e)
			lines = append(lines, m.symbol(lvl)+" "+p.Text(clean(e.Version.String()))+"  "+m.tone(lvl)(state))
		}
		return append(lines, "", m.keyHint("enter", "open its releases"))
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
