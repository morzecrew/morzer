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
	return []column{{title: "INSTALLATION"}, {title: "VERSION"}, {title: "STATE"}, {title: "ROOT", flex: true}}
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
	empty := "no release on any installation"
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
