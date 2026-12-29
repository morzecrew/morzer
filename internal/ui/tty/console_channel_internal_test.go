package tty

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The Channel row sets what the installation follows and turns its checks on and off,
// first what it lacks.
func TestTheChannelIsSetFromItsRow(t *testing.T) {
	const stable = "oci://registry.example/demo:stable"
	for name, tc := range map[string]struct {
		follows   *ops.Following
		check     string
		row, says string
		buttons   []string
	}{
		"none": {nil, "false", `·  Channel +none`, "it follows no channel Checks off",
			[]string{"Set channel  e", "Turn on checks", "Check for updates  c"}},
		"none, checks on": {nil, "true", `·  Channel +none`, "Checks on",
			[]string{"Set channel  e", "Turn off checks", "Check for updates  c"}},
		"none, not read yet": {nil, "", `·  Channel +none`, "Checks not read",
			[]string{"Set channel  e", "Check for updates  c"}},
		"set, not checked": {&ops.Following{Channel: stable}, "false", `·  Channel +stable +checks are off`, "Checks off With its checks off nothing newer",
			[]string{"Turn on checks", "Check for updates  c", "Change channel  e"}},
		"followed": {&ops.Following{Channel: stable, Polled: true}, "true", `✓  Channel +stable`, "Checks on, daily",
			[]string{"Check for updates  c", "Change channel  e", "Turn off checks"}},
		"followed on a schedule": {&ops.Following{Channel: stable, Polled: true, Schedule: "hourly"}, "true", `✓  Channel +stable`, "Checks on, hourly",
			[]string{"Check for updates  c", "Change channel  e", "Turn off checks"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := goldenChannel(t, tc.follows, tc.check)
			assert.Regexp(t, tc.row, tableLine(t, m, "Channel"))
			assert.Contains(t, previewText(m), tc.says)
			assert.Equal(t, tc.buttons, buttonsOf(m))
			assert.Contains(t, m.shownReads(), panelConfig, "which says whether it checks")
		})
	}

	m := goldenChannel(t, nil, "false")
	asked := reviewedChanges(m)
	pressOn(t, m, "Turn on checks")
	assert.Equal(t, []ConfigChange{{Name: updateCheck, Value: "true", Old: "false", Type: domain.ParamBool}}, *asked)

	m = goldenChannel(t, nil, "false")
	press(m, "e")
	assert.Equal(t, viewConfig, m.nav.view)
	require.Equal(t, sceneValue, m.scene(), "to be typed in its row")
	assert.Equal(t, updateChannel, m.nav.edit.key)

	m = goldenChannel(t, nil, "false")
	m.act.Review = nil
	assert.NotContains(t, buttonsOf(m), "Set channel  e", "a console that only observes changes nothing")
}

// An installation that follows no channel is not said to be up to date: its check looked
// where the release that runs came from, which its detail names, without a password.
func TestACheckWithNoChannelIsNotUpToDate(t *testing.T) {
	st := demoStatus()
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{checkAct}}, st)
	m.goRow(overviewList, rowChannel)
	landRun(m, m.key("c"))
	require.NotNil(t, m.run)
	ended(t, m, `{"ok":true,"data":{"ref":"oci://bot:hunter2@registry.example/demo:1.2.0","installed":"1.2.0","available":false}}`, nil)
	out := shown(m)
	assert.Contains(t, out, "✓ Nothing newer found")
	assert.NotContains(t, out, "p to date")
	assert.NotContains(t, out, "hunter2")
	assert.Contains(t, previewText(m), "registry.example/demo:1.2.0 Found nothing newer")
	press(m, "3")
	assert.NotContains(t, shown(m), "p to date")
}

// Whether a check's installation follows a channel is the check's to say: another one may
// be chosen by the time it ends.
func TestACheckIsOfItsOwnInstallation(t *testing.T) {
	st := demoStatus()
	st.Following = &ops.Following{Channel: "oci://registry.example/demo:stable", Polled: true}
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{checkAct}}, st)
	m.goRow(overviewList, rowChannel)
	landRun(m, m.key("c"))
	require.NotNil(t, m.run)
	m.selectProduct("wiki")
	ended(t, m, `{"ok":true,"data":{"follows_channel":true,"installed":"1.2.0","available":false}}`, nil)
	assert.Equal(t, "up to date", m.checks["demo"].said())
}

// A channel whose checks are off says so after one made by hand too.
func TestAManualCheckHidesNoChecksOff(t *testing.T) {
	m := goldenChannel(t, &ops.Following{Channel: "oci://registry.example/demo:stable"}, "false")
	m.checks = map[string]checked{"demo": {at: consoleClock.Add(-5 * time.Minute), followed: true}}
	assert.Regexp(t, `·  Channel +stable +checks are off . checked 5 min ago`, tableLine(t, m, "Channel"))
	m.checks = map[string]checked{"demo": {at: consoleClock, err: "no route"}}
	assert.Regexp(t, `·  Channel +stable +checks are off . cannot check`, tableLine(t, m, "Channel"))
}

// A read made on request says that it is being made again, for how long, and then that it
// just was: what it finds may be word for word what it found before.
func TestDoctorRunAgainIsSeen(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, demoStatus())
	m.key("d")
	assert.True(t, m.buttons()[0].faint, "it runs")
	answer(m, panelDoctor, ops.DoctorReport{}, nil)
	right := func() string { return columnText(m, panePreview) }
	assert.Contains(t, right(), "read at 12:31:08, just now")
	assert.False(t, m.buttons()[0].faint)
	m.now = func() time.Time { return consoleClock.Add(justRead) }
	assert.NotContains(t, right(), "just now")

	m.key("d")
	m.now = func() time.Time { return consoleClock.Add(justRead + 3*time.Second) }
	assert.Regexp(t, `Doctor .*running  3 s`, right())
	assert.NotContains(t, right(), "read at")
	assert.Equal(t, "Run again", m.buttons()[0].label)
	assert.True(t, m.buttons()[0].faint)

	// So does one after a run that failed, with no report to show, until it fails again.
	o := m.observation(panelKey{"demo", panelDoctor})
	o.value, o.err = nil, nil
	assert.Regexp(t, `Doctor .*running  3 s`, right())
	o.pending, o.err = false, errors.New("no")
	assert.Regexp(t, `Doctor .*not read`, right())

	// The status is read every two seconds, which nobody asked for: it says nothing.
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{svcUp}}, nil)
	o = m.observation(panelKey{"demo", panelStatus})
	o.pending = true
	assert.Empty(t, m.freshness(o, ""))
}
