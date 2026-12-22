package tty

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// updatingGolden is -update, which a test dependency registers already
// (charmbracelet/x/exp/golden): one flag rewrites every golden file.
func updatingGolden() bool {
	f := flag.Lookup("update")
	return f != nil && f.Value.String() == "true"
}

// The sizes every board is pinned at (spec 0086 row 12): the list alone with a
// strip of its detail, the places beside a list over its detail, and the three
// columns.
var goldenSizes = [][2]int{{80, 24}, {120, 40}, {170, 27}}

// goldenBoards are the boards as they ship (row 12): every place of one
// installation and of several, a review, a run going, done and failed, a run that
// put a newer morzer in place, a restore's question, the palette, the keys and
// setup. Colour is off, as in internal/ui/views' golden files: what is pinned is
// layout.
func goldenBoards(t *testing.T) map[string]func(t *testing.T) *consoleModel {
	one := func(tab string) func(t *testing.T) *consoleModel {
		return func(t *testing.T) *consoleModel {
			m := goldenDemo(t)
			press(m, tab)
			return m
		}
	}
	every := func(tab string) func(t *testing.T) *consoleModel {
		return func(t *testing.T) *consoleModel {
			m := goldenEvery(t)
			press(m, tab)
			return m
		}
	}
	return map[string]func(t *testing.T) *consoleModel{
		"one-overview":   one("1"),
		"one-services":   one("2"),
		"one-releases":   one("3"),
		"one-backups":    one("4"),
		"one-activity":   one("5"),
		"one-fleet":      one("6"),
		"every-overview": every("1"),
		"every-services": every("2"),
		"every-releases": every("3"),
		"every-backups":  every("4"),
		"every-activity": every("5"),
		"one-buttons": func(t *testing.T) *consoleModel {
			m := goldenDemo(t)
			presses(m, "1", "right")
			return m
		},
		"one-places": func(t *testing.T) *consoleModel {
			m := goldenDemo(t)
			presses(m, "1", "left")
			return m
		},
		"morzer": func(t *testing.T) *consoleModel {
			m := goldenEvery(t)
			m.jumpTo(viewMorzer)
			return m
		},
		"palette": func(t *testing.T) *consoleModel {
			m := goldenDemo(t)
			drain(m, m.key("ctrl+p"))
			return m
		},
		"keys": func(t *testing.T) *consoleModel {
			m := goldenDemo(t)
			press(m, "?")
			return m
		},
		"restore": func(t *testing.T) *consoleModel {
			f := &fakeAct{actions: []ConsoleAction{restoreAct}}
			m := demoBackups(t, f)
			drain(m, m.key("e"))
			require.NotNil(t, m.acting)
			require.Equal(t, actTyping, m.acting.stage)
			press(m, "i")
			return m
		},
		"review": func(t *testing.T) *consoleModel {
			m, _ := reviewed(t, ConsoleReview{Plan: "+ [1/2] take the backup\n+ [2/2] verify it\n", Passed: true, Steps: backupPlan})
			return m
		},
		"run-going": func(t *testing.T) *consoleModel {
			m, _ := runningConsole(t, backupPlan)
			emit(t, m, started("take", 0))
			return m
		},
		"run-done": func(t *testing.T) *consoleModel {
			m, _ := runningConsole(t, backupPlan)
			emit(t, m, started("take", 0), finished("take", 3*time.Second, nil), started("verify", 1), finished("verify", time.Second, nil))
			ended(t, m, `{"ok":true}`, nil)
			return m
		},
		"run-failed": func(t *testing.T) *consoleModel {
			m, _ := runningConsole(t, backupPlan)
			emit(t, m, started("take", 0))
			ended(t, m, `{"ok":false,"error":{"message":"the disk is full","hint":"free some space"}}`, errors.New("exit status 1"))
			return m
		},
		"run-restart": func(t *testing.T) *consoleModel {
			f := &fakeAct{actions: []ConsoleAction{selfAct}, review: ConsoleReview{Passed: true}}
			m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
			drain(m, m.key("u"))
			landRun(m, m.key("y"))
			require.NotNil(t, m.run)
			emit(t, m, append(selfUpdating(), finished("record", time.Second, nil))...)
			ended(t, m, `{"ok":true,"data":{"from":"0.26.0","to":"0.27.0","updated":true}}`, nil)
			return m
		},
		"setup": func(t *testing.T) *consoleModel {
			return setupConsole(t, &fakeAct{}, &fakeSetup{
				release:  SetupRelease{Profiles: []string{"embedded"}, Runtimes: []string{"docker", "quadlet"}},
				runtimes: []ops.RuntimeFound{{Name: "docker", Found: true}},
			}, nil)
		},
	}
}

// goldenDemo is one installation, demo, with something on every tab.
func goldenDemo(t *testing.T) *consoleModel {
	t.Helper()
	f := &fakeAct{actions: []ConsoleAction{backup}}
	st := demoStatus()
	st.Services = []ports.ServiceState{svcUp, svcDown}
	st.LastBackup = &ops.BackupSummary{ID: "bkp_2", At: at(3 * time.Hour), Size: 12 << 20}
	m := overviewWith(t, f, st)
	m.version = "0.26.0"
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{"demo": {
		{Version: domain.MustParseVersion("1.2.0"), Current: true}, {Version: domain.MustParseVersion("1.1.0"), Previous: true}}}, nil)
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_2", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(3 * time.Hour)},
		{ID: "op_1", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded, StartedAt: at(26 * time.Hour),
			From: domain.MustParseVersion("1.1.0"), To: domain.MustParseVersion("1.2.0")},
	}}, nil)
	press(m, "4")
	answer(m, panelBackups, []ports.BackupRef{
		{ID: "bkp_2", At: at(3 * time.Hour), Size: 12 << 20}, {ID: "bkp_1", At: at(27 * time.Hour), Size: 11 << 20}}, nil)
	press(m, "6")
	answer(m, panelFleet, ops.FleetReport{}, nil)
	return m
}

// goldenEvery is every installation, alpha and beta, beta with a release
// staged, and morzer's own row checked.
func goldenEvery(t *testing.T) *consoleModel {
	t.Helper()
	m := managerConsole(t, &fakeAct{actions: []ConsoleAction{selfAct}}, &fakeManager{consent: true, newer: "0.27.0"})
	listed(m, entries("alpha", "beta"), nil)
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", "2.1.0")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{
		"alpha": {Product: "alpha", InstallationID: "inst_alpha", Services: []ports.ServiceState{svcUp}, LastBackup: stored, BackupOverdue: true},
		"beta":  {Product: "beta", InstallationID: "inst_beta", Services: []ports.ServiceState{svcUp, svcDown}},
	}, nil)
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{
		"alpha": {{Version: domain.MustParseVersion("1.0.0"), Current: true}},
		"beta":  {{Version: domain.MustParseVersion("2.1.0"), Staged: true}, {Version: domain.MustParseVersion("2.0.0"), Current: true}},
	}, nil)
	machine(m, panelAllHistory, map[string]ops.History{
		"alpha": {Operations: []domain.OperationRecord{{ID: "op_a", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded,
			StartedAt: at(72 * time.Hour)}}},
		"beta": {Operations: []domain.OperationRecord{{ID: "op_b", Type: domain.OpTypeManagerUpdate, Status: domain.StatusSucceeded,
			StartedAt: at(5 * time.Hour)}}},
	}, nil)
	return m
}

// TestTheConsolesGoldenScreens pins each board at each size. -update
// rewrites them; a change shows as a diff of the screen.
func TestTheConsolesGoldenScreens(t *testing.T) {
	for name, board := range goldenBoards(t) {
		for _, size := range goldenSizes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size[0], size[1]), func(t *testing.T) {
				m := board(t)
				// The header's host strip as the CLI gives it.
				m.host, m.version = []string{"web-1", "Debian 13", "v0.26.0"}, "0.26.0"
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				got := strings.Join(trimmed(shown(m)), "\n") + "\n"
				path := filepath.Join("testdata", "console", fmt.Sprintf("%s-%dx%d.golden", name, size[0], size[1]))
				if updatingGolden() {
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
					require.NoError(t, os.WriteFile(path, []byte(got), 0o600))
				}
				want, err := os.ReadFile(path)
				require.NoError(t, err, "run go test -run TestTheConsolesGoldenScreens ./internal/ui/tty/ -update")
				assert.Equal(t, string(want), got)
			})
		}
	}
}

// Spec 0086 rows 4 and 12, the author's first note as a property: on every board
// one thing is lit, by its mark with colour off and by its ground with colour on,
// on the same row; none where Enter does nothing, as over a list with no row. The
// palette and the keys are
// boxes with a cursor of their own until P2, and the setup's form lights its own.
func TestExactlyOneThingIsLit(t *testing.T) {
	marked := regexp.MustCompile(`(?:^|│|\[)› `)
	none := map[string]bool{"palette": true, "keys": true, "setup": true, "run-going": true, "one-fleet": true}
	for name, board := range goldenBoards(t) {
		for _, size := range goldenSizes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size[0], size[1]), func(t *testing.T) {
				m := board(t)
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				rows := func(screen string, lit func(string) bool) []int {
					var out []int
					for i, l := range strings.Split(screen, "\n") {
						if lit(l) {
							out = append(out, i)
						}
					}
					return out
				}
				want := 1
				if none[name] {
					want = 0
				}
				off := rows(shown(m), func(l string) bool { return len(marked.FindAllString(l, -1)) > 0 })
				assert.Len(t, off, want, "with colour off:\n%s", shown(m))
				for _, l := range strings.Split(shown(m), "\n") {
					assert.LessOrEqual(t, len(marked.FindAllString(l, -1)), 1, "two on one row: %q", l)
				}
				for _, dark := range []bool{true, false} {
					m.palette = theme.NewConsoleOn(true, dark, colorprofile.TrueColor)
					open, _, _ := strings.Cut(m.palette.Lit("x"), "x")
					on := rows(m.View().Content, func(l string) bool { return strings.Contains(l, open) })
					assert.Equal(t, off, on, "with colour on, dark %t", dark)
				}
			})
		}
	}
}

// trimmed is a screen's lines without their trailing blanks, which a diff
// would otherwise be all of.
func trimmed(screen string) []string {
	lines := strings.Split(screen, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return lines
}
