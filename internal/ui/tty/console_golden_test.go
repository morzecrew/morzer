package tty

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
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
		"one-overview": one("1"),
		"one-services": one("2"),
		"one-releases": one("3"),
		"one-backups":  one("4"),
		"one-activity": one("5"),
		"one-fleet":    one("6"),
		"config":       func(t *testing.T) *consoleModel { return goldenConfig(t) },
		"config-text": func(t *testing.T) *consoleModel {
			m := goldenConfig(t)
			m.startEditor((&edits{}).editor())
			m.goRow(int(viewConfig), "routing_rules")
			return m
		},
		"config-open": func(t *testing.T) *consoleModel {
			m := goldenChange(t, "http_port")
			typed(m, "1")
			return m
		},
		"config-choice": func(t *testing.T) *consoleModel { return goldenChange(t, "exit_country") },
		"config-refused": func(t *testing.T) *consoleModel {
			m := goldenChange(t, "http_port")
			typed(m, "00")
			land(m, m.key("enter"))
			return m
		},
		"change-review": func(t *testing.T) *consoleModel {
			m := goldenChange(t, "http_port")
			m.nav.edit.input.SetValue("8443")
			land(m, m.key("enter"))
			return m
		},
		"quiet": func(t *testing.T) *consoleModel {
			m, _ := updatableConsole(t)
			drain(m, m.key("b"))
			landRun(m, m.key("enter"))
			require.NotNil(t, m.run)
			m.now = func() time.Time { return consoleClock.Add(4 * time.Second) }
			return m
		},
		"quiet-done": func(t *testing.T) *consoleModel {
			m, _ := updatableConsole(t)
			drain(m, m.key("b"))
			landRun(m, m.key("enter"))
			ran(t, m, `{}`)
			return m
		},
		"found": func(t *testing.T) *consoleModel {
			m, _ := updatableConsole(t)
			landRun(m, m.key("c"))
			ran(t, m, found13)
			return m
		},
		"review-opening": func(t *testing.T) *consoleModel {
			m, _ := updatableConsole(t)
			m.key("z")
			return m
		},
		"release-old": func(t *testing.T) *consoleModel { return goldenOld(t) },
		"prune-review": func(t *testing.T) *consoleModel {
			m := goldenOld(t)
			drain(m, m.key("x"))
			return m
		},
		"sync-off": func(t *testing.T) *consoleModel {
			return goldenSync(t, ops.SyncStatusReport{Target: "s3://acme-fleet/desired", AuthorityKeyID: "A1B2C3D4", Interval: "15m0s"})
		},
		"channel-none": func(t *testing.T) *consoleModel { return goldenChannel(t, nil, "false") },
		"doctor-again": func(t *testing.T) *consoleModel {
			m := goldenChannel(t, nil, "false")
			m.key("d")
			d := ops.DoctorReport{Results: []events.CheckResult{{ID: "backup.freshness", Status: events.CheckWarn,
				Message: "no backups exist", Remedy: "take one with `morzer backup`"}}}
			d.Summary.Warn = 1
			answer(m, panelDoctor, d, nil)
			m.key("d")
			m.now = func() time.Time { return consoleClock.Add(3 * time.Second) }
			return m
		},
		"sync-missing": func(t *testing.T) *consoleModel { return goldenSync(t, ops.SyncStatusReport{Interval: "15m0s"}) },
		"edit-review": func(t *testing.T) *consoleModel {
			m, opened := (&edits{saves: "# home\nproxy\n*  direct"}).editing(t)
			land(m, func() tea.Msg { return opened.closed(nil) })
			return m
		},
		"checks-off": func(t *testing.T) *consoleModel {
			m := goldenEditor(t, "")
			m.manager.asked = ManagerFound{TurnOn: "alpha"}
			m.goRow(int(viewMorzer), checksKey)
			return m
		},
		"editor-choice": func(t *testing.T) *consoleModel {
			m := goldenEditor(t, "")
			press(m, "e")
			return m
		},
		"config-drifted": func(t *testing.T) *consoleModel {
			m := goldenConfig(t)
			answer(m, panelDrift, ops.ConfigDiffReport{Release: "1.2.0", Targets: 2, Redacted: true, ServicesCompared: true,
				Drift:    []ops.TargetDiff{{Target: "/etc/demo/app.yaml", Diff: "--- 1.2.0\n+++ on disk\n@@ -1,2 +1,2 @@\n port: 8080\n-level: warning\n+level: debug\n"}},
				Services: []ops.ServiceDrift{{Service: "web", Declared: "sha256:aa", Running: []string{"sha256:bb"}}}}, nil)
			m.goRow(int(viewConfig), prefixFile+"/etc/demo/app.yaml")
			return m
		},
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
		"palette": func(t *testing.T) *consoleModel { return goldenCommands(t) },
		"palette-targets": func(t *testing.T) *consoleModel {
			return goldenCommands(t, "r", "e", "s", "t", "o", "down", "down", "down", "enter", "down")
		},
		"palette-typed": func(t *testing.T) *consoleModel { return goldenCommands(t, "r", "e", "s") },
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
			return updateReviewed(t)
		},
		"run-going": func(t *testing.T) *consoleModel {
			m := updateReviewed(t)
			press(m, "y")
			updateTo(t, m, "start-services")
			return m
		},
		"run-done": func(t *testing.T) *consoleModel {
			m := updateReviewed(t)
			press(m, "y")
			updateTo(t, m, "")
			ended(t, m, `{"ok":true}`, nil)
			answer(m, panelStatus, demoStatus(), nil)
			return m
		},
		"run-failed": func(t *testing.T) *consoleModel {
			m := updateReviewed(t)
			press(m, "y")
			updateTo(t, m, "start-services")
			emit(t, m, finished("start-services", 4*time.Second, &domain.Error{Message: "web did not start"}),
				undone("stage-release"))
			ended(t, m, `{"ok":false,"error":{"message":"the update failed and was put back","hint":"see morzer logs web"}}`, errors.New("exit status 1"))
			answer(m, panelStatus, demoStatus(), nil)
			return m
		},
		"quit": func(t *testing.T) *consoleModel {
			m, _ := runningConsole(t, backupPlan)
			emit(t, m, opStarted, started("take", 0))
			presses(m, "2", "q")
			return m
		},
		"dry-run": func(t *testing.T) *consoleModel {
			m, _ := reviewed(t, ConsoleReview{Plan: "+ [1/2] take the backup\n+ [2/2] verify it\n", Passed: true, Steps: backupPlan})
			press(m, "s")
			return m
		},
		"review-refused": func(t *testing.T) *consoleModel {
			m, _ := reviewed(t, ConsoleReview{Plan: "+ [1/2] take the backup\n\nerror: the lock is held\nhint:  wait for it\n"})
			return m
		},
		"log": func(t *testing.T) *consoleModel {
			m := goldenDemo(t)
			presses(m, "2", "l")
			answer(m, panelLogs, logTail{text: "app-web-1 | starting\napp-web-1 | ready"}, nil)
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
		"setup": func(t *testing.T) *consoleModel { return goldenSetup(t) },
		"setup-typed": func(t *testing.T) *consoleModel {
			m := goldenSetup(t, "alpha")
			land(m, m.openSetup())
			send(m, enter)
			typed(m, "./bundle")
			send(m, enter)
			typed(m, "wiki")
			return m
		},
		"setup-chosen": func(t *testing.T) *consoleModel {
			m := goldenSetup(t, "alpha")
			land(m, m.openSetup())
			send(m, enter)
			typed(m, "./bundle")
			send(m, enter)
			m.toQuestion("runtime")
			return m
		},
	}
}

// goldenSetup is a machine to set an installation up on, with products on it.
func goldenSetup(t *testing.T, products ...string) *consoleModel {
	return setupConsole(t, &fakeAct{}, &fakeSetup{
		release:  SetupRelease{Profiles: []string{"embedded"}, Runtimes: []string{"docker", "quadlet"}},
		runtimes: []ops.RuntimeFound{{Name: "docker", Found: true}, {Name: "quadlet", Problem: "podman is not installed"}},
	}, nil, products...)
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
	answer(m, panelSync, ops.SyncStatusReport{}, nil)
	return m
}

// goldenConfig is goldenDemo's Config: parameters of every kind of value, and some of
// each group's settings.
func goldenConfig(t *testing.T) *consoleModel {
	t.Helper()
	m := goldenDemo(t)
	press(m, "7")
	str := func(s string) *string { return &s }
	answer(m, panelConfig, ConsoleConfig{
		Parameters: ops.ConfigReport{Product: "demo", Release: "1.2.0", Parameters: []ops.ConfigEntry{
			{Name: "exit_country", Type: domain.ParamEnum, Value: "de", Default: str("de"), Source: "release", Values: []string{"de", "nl", "se"},
				Description: "where traffic leaves"},
			{Name: "http_port", Type: domain.ParamPort, Value: "8080", Default: str("80"), Source: "installation", Services: []string{"web"},
				Description: "the port the web server answers on"},
			{Name: "motto", Type: domain.ParamString, Source: "release", Description: "what the first page says"},
			{Name: "routing_rules", Type: domain.ParamText, Source: "installation", Default: str(""), Services: []string{"web"},
				Value: "# home\n192.168.0.0/16     direct\n10.0.0.0/8         direct\n\n# work\n*.corp.example     direct\n*                  proxy", Description: "which addresses skip the proxy"},
			{Name: "tracing", Type: domain.ParamBool, Value: "false", Default: str("false"), Source: "release"},
		}},
		Settings: ops.SettingsReport{Settings: []ops.SettingEntry{
			{Name: "backup.scheduled", Type: domain.ParamBool, Value: "true", Default: "true", Description: "whether this manager runs backups on a timer at all"},
			{Name: "doctor.schedule", Type: domain.ParamString, Description: "when the scheduled doctor runs, as a systemd OnCalendar expression"},
			{Name: "fleet.interval", Type: domain.ParamDuration, Value: "15m0s", Default: "15m0s"},
			{Name: "installation.profile", Type: domain.ParamString, Value: "small", Set: true},
			{Name: "retention.backups", Type: domain.ParamInt, Value: "10", Set: true, Description: "how many of the newest backups retention keeps"},
			{Name: "retention.operations", Type: domain.ParamInt},
			{Name: "retention.releases", Type: domain.ParamInt, Value: "3", Default: "3"},
			{Name: "sync.enabled", Type: domain.ParamBool, Value: "false", Default: "false"},
			{Name: "update.channel", Type: domain.ParamString, Value: "ghcr.io/acme/demo:stable", Set: true},
			{Name: "update.check", Type: domain.ParamBool, Value: "true", Default: "false", Set: true},
		}},
	}, nil)
	answer(m, panelDrift, ops.ConfigDiffReport{Release: "1.2.0", Targets: 2, Redacted: true, ServicesCompared: true}, nil)
	return m
}

// goldenChange is goldenConfig with a value open, whose dry run takes 8443 alone.
func goldenChange(t *testing.T, key string) *consoleModel {
	t.Helper()
	m := goldenConfig(t)
	m.act = changing(t)
	m.goRow(int(viewConfig), key)
	m.key("enter")
	require.Equal(t, sceneValue, m.scene())
	return m
}

// goldenOld is goldenDemo's Releases on one that is old, of two.
func goldenOld(t *testing.T) *consoleModel {
	t.Helper()
	m := goldenDemo(t)
	entry := func(v string) ops.ReleaseEntry {
		return ops.ReleaseEntry{Version: domain.MustParseVersion(v), Root: "/opt/demo/releases/" + v}
	}
	kept := []ops.ReleaseEntry{entry("1.3.0"), entry("1.2.0"), entry("1.1.0"), entry("1.0.0"), entry("0.9.0"), entry("0.8.1")}
	kept[0].Staged, kept[1].Current, kept[2].Previous, kept[4].Old, kept[5].Old = true, true, true, true, true
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{"demo": kept}, nil)
	prune := demoAct("remove 2 old releases", "release", "prune", "--keep=1")
	prune.Keeps = kept[:4]
	prune.Removes, prune.Does = []string{"0.9.0", "0.8.1"}, "removes the releases past what retention.releases keeps, and the images only they use"
	m.act = (&fakeAct{actions: []ConsoleAction{backup, prune}, review: ConsoleReview{Passed: true,
		Plan: "would remove 2 release(s): [0.9.0 0.8.1]\n",
		Prune: &ops.PruneResult{DryRun: true, Removed: []string{"0.9.0", "0.8.1"}, Retained: 1,
			Images: ops.ImagesPrune{Removed: []string{"a", "b", "c"}, Kept: []ops.KeptImage{{Ref: "d", Why: "a container uses it"}}}}}}).act(t)
	press(m, "3")
	m.goRow(int(viewReleases), "demo/0.9.0")
	return m
}

// goldenSync is goldenDemo's Overview on Sync, as r has it.
func goldenSync(t *testing.T, r ops.SyncStatusReport) *consoleModel {
	t.Helper()
	m := goldenConfig(t)
	m.act = changing(t)
	c, _ := m.peek(panelKey{"demo", panelConfig}).value.(ConsoleConfig)
	c.Command = "sudo morzer --product=demo config"
	c.Settings.Settings = append(c.Settings.Settings,
		ops.SettingEntry{Name: "sync.authority", Type: domain.ParamString, Trust: true},
		ops.SettingEntry{Name: "sync.target", Type: domain.ParamString, Value: r.Target, Set: r.Target != ""})
	answer(m, panelConfig, c, nil)
	press(m, "1")
	answer(m, panelSync, r, nil)
	m.goRow(overviewList, rowSync)
	return m
}

// goldenChannel is goldenDemo's Overview on Channel: what it follows, nil for nothing,
// and update.check, "" while Config is not read.
func goldenChannel(t *testing.T, f *ops.Following, check string) *consoleModel {
	t.Helper()
	m := goldenSync(t, ops.SyncStatusReport{})
	st, _ := m.status()
	st.Following = f
	answer(m, panelStatus, st, nil)
	c := settingsOf(ops.SettingEntry{Name: updateChannel, Type: domain.ParamString},
		ops.SettingEntry{Name: updateCheck, Type: domain.ParamBool, Value: check})
	if check == "" {
		c = ConsoleConfig{}
	}
	answer(m, panelConfig, c, nil)
	m.goRow(overviewList, rowChannel)
	return m
}

// goldenEditor is Settings on its Editor, on a machine with nano and vim, vim in
// $EDITOR and kept the one chosen.
func goldenEditor(t *testing.T, kept string) *consoleModel {
	t.Helper()
	m := goldenEvery(t)
	m.act = changing(t)
	m.startEditor(ConsoleEditor{Default: "vim", From: "$EDITOR", Found: []string{"nano", "vim"},
		Load: func() (string, error) { return kept, nil },
		Open: func(context.Context, string, string, string) (EditedFile, error) {
			return EditedFile{}, errors.New("no editor here")
		}})
	m.jumpTo(viewMorzer)
	m.goRow(int(viewMorzer), editorKey)
	return m
}

// changing is a CLI whose config set takes 8443 for a port, and any other value.
func changing(t *testing.T) ConsoleAct {
	t.Helper()
	act := (&fakeAct{}).act(t)
	act.Review = func(_ context.Context, _ string, a ConsoleAction) (ConsoleReview, error) {
		c := *a.Change
		a.Args, a.Does = []string{"config", "set", "--", c.Name + "=" + c.Value}, "records it"
		if c.Unset {
			a.Args = []string{"config", "unset", "--", c.Name}
		}
		if c.File != "" {
			a.Args = []string{"config", "set", "--set-file=" + c.Name + "=" + c.File}
		}
		a.Line = "morzer --product=demo " + strings.Join(a.Args, " ")
		if c.Type == domain.ParamPort && !c.Unset && c.Value != "8443" {
			return ConsoleReview{Action: a, Plan: "error: parameter \"http_port\"\nhint:  http_port takes a port value; default 80\n"}, nil
		}
		r := ConsoleReview{Action: a, Passed: true, Plan: "would record it"}
		if len(c.Services) > 0 {
			r.Steps = []ReviewStep{{ID: "record-parameters", Description: "record parameters", WillRun: true},
				{ID: "render-configuration", Description: "render the configuration"},
				{ID: "recreate-services", Description: "re-create web", WillRun: true}}
		}
		return r, nil
	}
	return act
}

// goldenCommands is goldenDemo's commands, several targets to most, after keys.
func goldenCommands(t *testing.T, keys ...string) *consoleModel {
	t.Helper()
	m := goldenDemo(t)
	m.act = (&fakeAct{actions: manyActions()}).act(t)
	drain(m, m.key("ctrl+p"))
	presses(m, keys...)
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
				m.host, m.version, m.path = []string{"web-1", "Debian 13", "v0.26.0"}, "0.26.0", "/usr/local/bin/morzer"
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
// on the same cells; none where Enter does nothing, as over the keys, a log and a review
// still being read.
func TestExactlyOneThingIsLit(t *testing.T) {
	none := map[string]bool{"keys": true, "log": true, "dry-run": true, "review-opening": true}
	for name, board := range goldenBoards(t) {
		for _, size := range goldenSizes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size[0], size[1]), func(t *testing.T) {
				m := board(t)
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				off, across := litOff(m), m.buttonsAcross()
				if none[name] {
					assert.Empty(t, off, shown(m))
				} else {
					require.Len(t, off, 1, "with colour off:\n%s", shown(m))
				}
				for _, dark := range []bool{true, false} {
					m.palette = theme.NewConsoleOn(true, dark, colorprofile.TrueColor)
					open, end, _ := strings.Cut(m.palette.Lit("x"), "x")
					var on []lit
					for i, l := range strings.Split(m.View().Content, "\n") {
						for before, rest, ok := strings.Cut(l, open); ok; before, rest, ok = strings.Cut(rest, open) {
							text, after, _ := strings.Cut(rest, end)
							on = append(on, lit{i, strings.Join(strings.Fields(stripped(text)), " ")})
							_, rest = before, after
						}
					}
					require.Len(t, on, len(off), "with colour on, dark %t", dark)
					for i := range on {
						if m.buttonsAcross() == across {
							// With colour off a button is wider, and its row can hold fewer.
							assert.Equal(t, off[i].row, on[i].row)
						}
						assert.NotEmpty(t, on[i].text)
						assert.True(t, strings.HasPrefix(off[i].text, on[i].text) || strings.HasPrefix(on[i].text, off[i].text),
							"marked %q, on the accent ground %q", off[i].text, on[i].text)
					}
				}
			})
		}
	}
}

// lit is what the screen marks as what Enter acts on: its row and its words.
type lit struct {
	row  int
	text string
}

// litOff are the things marked with colour off, each with the words after its
// mark, to the end of the button or of the column.
func litOff(m *consoleModel) []lit {
	marked := regexp.MustCompile(`(?:^|│|\[)› ([^│\]]*)`)
	var out []lit
	for i, l := range strings.Split(shown(m), "\n") {
		for _, f := range marked.FindAllStringSubmatch(l, -1) {
			out = append(out, lit{i, strings.Join(strings.Fields(f[1]), " ")})
		}
	}
	return out
}

// What is lit is what Enter does (spec 0086 §6), on each place, on its list and
// on every button of it: a place goes to its list, a row to its buttons, and a
// button does what its key does.
func TestEnterDoesWhatIsLit(t *testing.T) {
	for name, board := range goldenBoards(t) {
		if m := board(t); m.scene() != sceneNone {
			continue // a question's buttons: TestTheLightIsOnTheButtonEnterPresses
		}
		for _, size := range goldenSizes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size[0], size[1]), func(t *testing.T) {
				open := func(focus paneKind, button int) (*consoleModel, string) {
					m := board(t)
					m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					m.nav.focus, m.nav.button = focus, button
					on := litOff(m)
					require.Len(t, on, 1, shown(m))
					return m, on[0].text
				}
				m, _ := open(paneRail, 0)
				m.key("enter")
				assert.Equal(t, paneTable, m.focused(), "a place goes to its list")

				m, text := open(paneTable, 0)
				if m.nav.view == viewRun {
					assert.Contains(t, text, m.runPlan().step().name)
					m.key("enter")
					assert.Contains(t, litOff(m)[0].text, clean(m.buttons()[0].label), "the run's step goes to its buttons")
				} else if len(m.listRows(m.listID())) > 0 {
					row, _ := m.currentRow(m.listID())
					cell := row.cells[slices.IndexFunc(row.cells, func(c string) bool { return stripped(c) != "" })]
					assert.Contains(t, text, strings.Fields(stripped(cell))[0])
					m.key("enter")
					assert.Equal(t, panePreview, m.focused(), "a row goes to its buttons")
					assert.Contains(t, litOff(m)[0].text, clean(m.buttons()[0].label), "and lights the first")
				} else {
					assert.Contains(t, text, m.buttons()[0].label, "an empty list lights the first button")
				}
				for i, b := range m.buttons() {
					m, text := open(panePreview, i)
					assert.Contains(t, text, strings.TrimSpace(clean(b.label)))
					if b.key == "" {
						continue
					}
					m.key("enter")
					by, _ := open(panePreview, i)
					by.key(b.key)
					assert.Equal(t, shown(by), shown(m), "%s is not what %s does", b.label, b.key)
				}
			})
		}
	}
}

// The columns start at the same cells on every place at one size (spec 0086
// §6), so moving between places moves nothing but what they hold.
func TestTheColumnsStayWhereTheyAre(t *testing.T) {
	for _, size := range append(goldenSizes, [2]int{60, 16}, [2]int{149, 30}, [2]int{150, 30}) {
		var first *layout
		for name, board := range goldenBoards(t) {
			m := board(t)
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			if s := m.scene(); m.empty() || s == sceneLog || !m.placesFit() && s != sceneNone && (s != sceneCommands || size[1] < shortH) {
				// A log is over the list and the detail, a narrow terminal
				// gives a question the screen, and a short one too shows what
				// a command does under it.
				continue
			}
			m.nav.focus = paneTable
			lay := m.layout()
			lay.list.h, lay.detail.h, lay.detail.y, lay.strip = 0, 0, 0, rect{} // the line of what runs takes a row
			if first == nil {
				first = &lay
			}
			assert.Equal(t, *first, lay, "%s at %v", name, size)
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
