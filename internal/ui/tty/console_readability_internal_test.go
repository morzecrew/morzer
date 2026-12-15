package tty

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// opening is the escape sequence a palette role opens its text with.
func opening(styled string) string { return strings.SplitN(styled, "x", 2)[0] }

// The status bar's keys are dimmed: the key in the secondary role, what it
// does in faint, and nothing in the accent, since `?` lists every key at
// full contrast.
func TestTheKeyHintsAreDimmed(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo"}, nil)
	p := m.palette
	require.NotEmpty(t, opening(p.Faint("x")))

	bar := m.statusBar()
	assert.NotContains(t, bar, opening(p.Accent("x")), "a key in the accent")
	assert.Contains(t, bar, opening(p.Secondary("x"))+"?", "the key in the secondary role")
	assert.Contains(t, bar, opening(p.Faint("x"))+"all keys", "what it does in faint")
	assert.Contains(t, m.readState(), opening(p.Faint("x"))+"refresh", "and the header's, at its right")

	foot := m.box(rect{0, 0, 60, 4}, "x", false, nil, m.freshness(m.peek(panelKey{"demo", panelStatus}), m.keyHint("J/K", "scroll")))
	assert.Contains(t, foot[len(foot)-1], opening(p.Faint("x"))+"scroll", "a pane's keys are dimmed too")
}

// A polled read on schedule says nothing of when it was read, so nothing
// ticks; one late past twice its interval says as of when, in its pane and
// in the header; a read made only on request says when it was read.
func TestAReadSaysWhenOnlyWhenItIsLate(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo"}, nil)
	s := shown(m)
	assert.NotContains(t, s, "read just now")
	assert.NotContains(t, s, "as of")
	bar := lineOf(t, s, "r refresh")
	assert.Contains(t, bar, "●  r refresh", "a steady mark, and no age")
	assert.NotContains(t, bar, "read ")

	m.now = func() time.Time { return consoleClock.Add(3 * time.Second) }
	assert.NotContains(t, shown(m), "as of", "under twice the status's two seconds")

	m.now = func() time.Time { return consoleClock.Add(5 * time.Second) }
	s = shown(m)
	assert.Contains(t, lineOf(t, s, "r refresh"), "as of 12:31:08  r refresh")
	assert.Contains(t, s, "as of 12:31:08 · j/k scroll", "the overview's footer")

	m.observation(panelKey{"demo", panelStatus}).pending = true
	assert.NotContains(t, shown(m), "as of", "a read out for it is not late yet")
	m.observation(panelKey{"demo", panelStatus}).pending = false

	m.now = func() time.Time { return consoleClock }
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "app", Container: "demo-app-1", State: "running"}}}, nil)
	m.key("2")
	m.key("enter")
	answer(m, panelLogs, logTail{service: "app", text: "up"}, nil)
	assert.Contains(t, shown(m), "read at 12:31:08 · j/k scroll")
	m.now = func() time.Time { return consoleClock.Add(time.Minute) }
	assert.Contains(t, shown(m), "read at 12:31:08", "a log read on request does not grow late")
}

// A pane's footer keeps only keys the status bar does not show.
func TestAPaneFooterKeepsOnlyItsOwnKeys(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "app", Container: "demo-app-1", State: "running"}}}, nil)
	// The journal pane is every installation's.
	m.railChoose(railItem{})
	s := shown(m)
	assert.NotContains(t, s, "enter opens")
	assert.NotContains(t, s, "5 for all")
	assert.Contains(t, s, "5 all of it", "Activity is 5 under every installation")
	m.railChoose(railItem{product: "demo"})
	m.key("2")
	assert.NotContains(t, shown(m), "enter its log")
}

// The services table draws an image as its name and tag, and no IMAGE
// column where no service has an image; the preview keeps the reference.
func TestTheServicesTableShowsAnImageByNameAndTag(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	ref := "ghcr.io/morzecrew/xray:26.11.9@sha256:" + strings.Repeat("6c", 32)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "xray", Container: "demo-xray-1", State: "running", Image: ref}}}, nil)
	m.key("2")
	rows := m.listRows(int(viewServices))
	require.Len(t, rows, 1)
	row := stripped(strings.Join(rows[0].cells, "  "))
	assert.Contains(t, row, "ghcr.io/morzecrew/xray:26.11.9")
	cols, _, _ := m.viewColumns()
	drawn := stripped(strings.Join(m.drawTable(cols, rows, int(viewServices), 120, 10), "\n"))
	assert.Contains(t, drawn, "ghcr.io/morzecrew/xray:26.11.9", "the table draws it")
	assert.NotContains(t, drawn, "@sha256")
	assert.NotContains(t, row, "@sha256")
	assert.Contains(t, previewText(m), "xray:26.11.9@sha256:6c6c", "the preview keeps the reference")

	n := newTestConsole(t, 160, 30, nil)
	listed(n, entries("demo"), nil)
	answer(n, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "killswitch", Container: "killswitch", State: "running"}}}, nil)
	n.key("2")
	head := lineOf(t, shown(n), "SERVICE")
	assert.NotContains(t, head, "IMAGE", "no service has an image")
	assert.Contains(t, head, "STATUS")
}

// One service's log drops the prefix every line of it carries; replicas
// keep theirs, which tell them apart, and so does every service's log.
func TestOneServicesLogDropsItsOwnPrefix(t *testing.T) {
	assert.Equal(t, []string{"on", "", "off"}, unprefixed("killswitch", nil, []string{"killswitch-1  | on", "", "killswitch-1  | off"}))
	assert.Equal(t, []string{"on", ""}, unprefixed("killswitch", nil, []string{"killswitch | on", "killswitch |"}), "launchd's reader, and an empty line")
	replicas := []string{"app-1  | up", "app-2  | up"}
	assert.Equal(t, replicas, unprefixed("app", nil, replicas))
	other := []string{"db-1  | up"}
	assert.Equal(t, other, unprefixed("app", nil, other), "another service's prefix")
	assert.Equal(t, []string{"plain line"}, unprefixed("app", nil, []string{"plain line"}))
	assert.Equal(t, []string{"up"}, unprefixed("web", []string{"systemd-demo-web"}, []string{"systemd-demo-web | up"}), "Quadlet's, by its container")
	two := []string{"systemd-demo-web | up", "systemd-demo-web-2 | up"}
	assert.Equal(t, two, unprefixed("web", []string{"systemd-demo-web", "systemd-demo-web-2"}, two), "two containers of one service")
	one := []string{"app-2  | event"}
	assert.Equal(t, one, unprefixed("app", []string{"demo-app-1", "demo-app-2"}, one), "one replica's lines, of a service with two")
	assert.Equal(t, one, unprefixed("app", []string{"demo-app-1"}, one), "a replica status no longer lists")
	assert.Equal(t, []string{"event"}, unprefixed("app", []string{"demo-app-1"}, []string{"app-1  | event"}), "the one container's own")

	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "killswitch", Container: "demo-killswitch-1", State: "running"}}}, nil)
	m.key("2")
	m.key("enter")
	answer(m, panelLogs, logTail{service: "killswitch", text: "killswitch-1  | killswitch: on\nkillswitch-1  | done\n"}, nil)
	assert.Contains(t, previewText(m), "Log killswitch killswitch: on done")
}
