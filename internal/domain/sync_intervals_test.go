package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// intervalsInstallation is a machine that allows a document's intervals and
// applied document 40, which asked for them.
func intervalsInstallation(asked domain.SyncIntervals) domain.Installation {
	asked.Serial, asked.AuthorityKeyID, asked.State = 40, "K", domain.IntervalsApplied
	return domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{{URL: "s3://b/p"}}},
		Sync: domain.SyncConfig{
			Enabled: true, Target: "s3://b/state", Authority: domain.AuthorityKeys{"RWQfakekey"}, Interval: "15m",
			AllowIntervals: domain.AllowIntervalsBounded,
			Applied:        &domain.SyncDocument{Serial: 40, AuthorityKeyID: "K"},
			Intervals:      &asked,
		},
	}
}

// A document's intervals hold only while the machine allows them, they were
// taken, and the document applied is the one that set them; otherwise the
// machine's own are in force (RFC 0070 decision 9).
func TestADocumentsIntervalsAreInForceOnlyWithItsDocument(t *testing.T) {
	inst := intervalsInstallation(domain.SyncIntervals{Interval: "2m", FleetInterval: "30m"})
	assert.True(t, inst.Sync.IntervalsInForce())
	assert.Equal(t, 2*time.Minute, inst.Sync.SyncInterval())
	assert.Equal(t, 15*time.Minute, inst.Sync.LocalSyncInterval(), "config get reads the machine's own")
	assert.Equal(t, domain.IntervalInForce{Name: "fleet.interval", Value: 30 * time.Minute, Document: true},
		inst.FleetIntervalInForce())

	for name, change := range map[string]func(*domain.Installation){
		"switched off":     func(i *domain.Installation) { i.Sync.AllowIntervals = "" },
		"refused":          func(i *domain.Installation) { i.Sync.Intervals.State = domain.IntervalsRefused },
		"another document": func(i *domain.Installation) { i.Sync.Applied.Serial = 41 },
		"another key":      func(i *domain.Installation) { i.Sync.Applied.AuthorityKeyID = "L" },
		"none applied":     func(i *domain.Installation) { i.Sync.Applied = nil },
	} {
		t.Run(name, func(t *testing.T) {
			i := intervalsInstallation(domain.SyncIntervals{Interval: "2m", FleetInterval: "30m"})
			change(&i)
			assert.False(t, i.Sync.IntervalsInForce())
			assert.Equal(t, 15*time.Minute, i.Sync.SyncInterval())
			assert.Equal(t, domain.IntervalInForce{Name: "fleet.interval"}, i.FleetIntervalInForce(),
				"a machine with no fleet.interval of its own runs the calendar")
		})
	}

	none := intervalsInstallation(domain.SyncIntervals{FleetInterval: "30m"})
	assert.Equal(t, domain.IntervalInForce{Name: "sync.interval", Value: 15 * time.Minute},
		none.Sync.SyncIntervalInForce(), "a key the document left out is the machine's own")
}

// A document's value is held within the operator's bounds, never below the
// target's floor, and a bound changed later holds it at once, since what is
// in force is computed where it is read (decisions 2, 6 and 23).
func TestADocumentsIntervalsAreHeldWithinTheBounds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		asked domain.SyncIntervals
		set   func(*domain.Installation)
		want  []domain.IntervalInForce
	}{
		{
			name:  "within the defaults",
			asked: domain.SyncIntervals{Interval: "5m", HintInterval: "30s", FleetInterval: "10m"},
			want: []domain.IntervalInForce{
				{Name: "sync.interval", Value: 5 * time.Minute, Document: true},
				{Name: "sync.hint_interval", Value: 30 * time.Second, Document: true},
				{Name: "fleet.interval", Value: 10 * time.Minute, Document: true},
			},
		},
		{
			name:  "past the defaults both ways",
			asked: domain.SyncIntervals{Interval: "10s", HintInterval: "1h", FleetInterval: "2h"},
			want: []domain.IntervalInForce{
				{Name: "sync.interval", Value: time.Minute, Document: true, Bound: "min"},
				{Name: "sync.hint_interval", Value: 10 * time.Minute, Document: true, Bound: "max"},
				{Name: "fleet.interval", Value: time.Hour, Document: true, Bound: "max"},
			},
		},
		{
			name:  "the operator's bounds",
			asked: domain.SyncIntervals{Interval: "2m", FleetInterval: "5m"},
			set: func(i *domain.Installation) {
				i.Sync.IntervalMin, i.Policy.FleetIntervalMax = "5m", "2m"
			},
			want: []domain.IntervalInForce{
				{Name: "sync.interval", Value: 5 * time.Minute, Document: true, Bound: "min"},
				{Name: "sync.hint_interval", Value: domain.DefaultSyncHintInterval},
				{Name: "fleet.interval", Value: 2 * time.Minute, Document: true, Bound: "max"},
			},
		},
		{
			// The doc note: a git target's floor is 10s, and its
			// interval_min still defaults to a minute.
			name:  "a git target at the default bound",
			asked: domain.SyncIntervals{Interval: "10s"},
			set:   func(i *domain.Installation) { i.Sync.Target = "git+https://git.example.com/state.git" },
			want: []domain.IntervalInForce{
				{Name: "sync.interval", Value: time.Minute, Document: true, Bound: "min"},
				{Name: "sync.hint_interval", Value: domain.DefaultSyncHintInterval},
				{Name: "fleet.interval"},
			},
		},
		{
			name:  "a git target the operator lowered",
			asked: domain.SyncIntervals{Interval: "10s"},
			set: func(i *domain.Installation) {
				i.Sync.Target, i.Sync.IntervalMin = "git+https://git.example.com/state.git", "10s"
			},
			want: []domain.IntervalInForce{
				{Name: "sync.interval", Value: 10 * time.Second, Document: true},
				{Name: "sync.hint_interval", Value: domain.DefaultSyncHintInterval},
				{Name: "fleet.interval"},
			},
		},
		{
			// A hand edit Validate refuses: the floor still wins.
			name:  "a bound under the floor",
			asked: domain.SyncIntervals{Interval: "10s"},
			set:   func(i *domain.Installation) { i.Sync.IntervalMin = "10s" },
			want: []domain.IntervalInForce{
				{Name: "sync.interval", Value: time.Minute, Document: true, Bound: "min"},
				{Name: "sync.hint_interval", Value: domain.DefaultSyncHintInterval},
				{Name: "fleet.interval"},
			},
		},
		{
			// The same hand edit from above: a maximum under the floor
			// still holds the value at the floor, never below it.
			name:  "a maximum under the floor",
			asked: domain.SyncIntervals{Interval: "2m"},
			set:   func(i *domain.Installation) { i.Sync.IntervalMax = "30s" },
			want: []domain.IntervalInForce{
				{Name: "sync.interval", Value: time.Minute, Document: true, Bound: "max"},
				{Name: "sync.hint_interval", Value: domain.DefaultSyncHintInterval},
				{Name: "fleet.interval"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := intervalsInstallation(tc.asked)
			if tc.set != nil {
				tc.set(&inst)
			}
			assert.Equal(t, tc.want, inst.IntervalsInForce())
		})
	}
}

// The bounds are refused below their floor for the target kind, past the
// other bound, and the fleet timer on both a calendar and an interval
// (decisions 6 and 20).
func TestTheIntervalBoundsAndTheFleetIntervalAreValidated(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*domain.Installation)
		want string
	}{
		{"both fleet timers", func(i *domain.Installation) {
			i.Policy.FleetSchedule, i.Policy.FleetInterval = "hourly", "15m"
		}, "policy.fleet_interval: is set beside policy.fleet_schedule"},
		{"a fleet interval under a minute", func(i *domain.Installation) { i.Policy.FleetInterval = "30s" },
			"policy.fleet_interval: is not a duration of at least 1m"},
		{"a fleet heartbeat under a minute", func(i *domain.Installation) { i.Policy.FleetHeartbeat = "30s" },
			"policy.fleet_heartbeat: is not a duration of at least 1m"},
		{"a bound under the floor", func(i *domain.Installation) { i.Sync.IntervalMin = "10s" },
			"sync.interval_min: is shorter than 1m0s"},
		{"a minimum past the maximum", func(i *domain.Installation) { i.Policy.FleetIntervalMin = "2h" },
			"policy.fleet_interval_min: 2h0m0s is longer than fleet.interval_max 1h0m0s"},
		{"a bound that is not a duration", func(i *domain.Installation) { i.Sync.HintIntervalMax = "soon" },
			"sync.hint_interval_max: is not a duration"},
		{"a minimum that is not a duration", func(i *domain.Installation) { i.Sync.HintIntervalMin = "soon" },
			"sync.hint_interval_min: is not a duration"},
		{"a minimum past a maximum set", func(i *domain.Installation) { i.Sync.IntervalMin, i.Sync.IntervalMax = "5m", "2m" },
			"sync.interval_min: 5m0s is longer than sync.interval_max 2m0s"},
		{"an unknown switch", func(i *domain.Installation) { i.Sync.AllowIntervals = "ungated" },
			"sync.allow_intervals: is not off or bounded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := intervalsInstallation(domain.SyncIntervals{Interval: "2m"})
			tc.set(&inst)
			err := inst.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	inst := intervalsInstallation(domain.SyncIntervals{Interval: "2m"})
	inst.Sync.Target, inst.Sync.IntervalMin = "git+https://git.example.com/state.git", "10s"
	inst.Policy.FleetInterval = "15m"
	require.NoError(t, inst.Validate(), "a git target takes a bound down to its own floor")
}

// The row carries the one fleet timer that runs and the intervals in force,
// and of the document only which fields it set and which it held to a bound:
// never a value the authority sent (decision 21).
func TestTheRowCarriesTheIntervalsInForceAndNeverWhatTheDocumentAsked(t *testing.T) {
	assert.GreaterOrEqual(t, domain.FleetSchemaVersion, 7, "the intervals are a schema 7 field")

	inst := intervalsInstallation(domain.SyncIntervals{Interval: "7s", HintInterval: "45s", FleetInterval: "17m"})
	inst.Sync.Hint = "_morzer.demo.example.com"
	inst.Policy.FleetSchedule = "hourly"
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	assert.Equal(t, "17m0s", row.FleetInterval)
	assert.Empty(t, row.FleetSchedule, "the row names both timers")
	require.NotNil(t, row.Sync)
	assert.Equal(t, "1m0s", row.Sync.Interval)
	assert.Equal(t, "45s", row.Sync.HintInterval)
	require.NotNil(t, row.Sync.Intervals)
	assert.Equal(t, domain.FleetSyncIntervals{
		State:   domain.IntervalsApplied,
		Names:   []string{"sync.interval", "sync.hint_interval", "fleet.interval"},
		Clamped: []domain.IntervalClamp{{Name: "sync.interval", Bound: "min"}},
	}, *row.Sync.Intervals)
	body, err := json.Marshal(row)
	require.NoError(t, err)
	assert.NotContains(t, string(body), `"7s"`, "the row carries a value the authority sent")

	inst.Sync.Hint, inst.Sync.Intervals = "", nil
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	assert.Equal(t, "hourly", row.FleetSchedule)
	assert.Empty(t, row.FleetInterval)
	assert.Empty(t, row.Sync.HintInterval, "a hint interval with no hint")
	assert.Nil(t, row.Sync.Intervals)

	inst.Backup.Targets = nil
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	assert.Empty(t, row.FleetSchedule+row.FleetInterval, "a fleet timer with no target to publish to")

	// A row read back from a shared target is bounded as one written is.
	read := domain.FleetRow{Sync: &domain.FleetSync{Intervals: &domain.FleetSyncIntervals{
		Names: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m", "n", "o", "p", "q"},
	}}}
	assert.Len(t, read.Bounded().Sync.Intervals.Names, 3, "a row read back names more fields than a document sets")
}
