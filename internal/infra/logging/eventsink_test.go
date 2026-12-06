package logging_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/logging"
)

// The log holds what tells one event from another of its kind: a plan's dry
// run and its steps, and a check's id and status, as fields (#581). A step's
// diff stays out: it is rendered configuration.
func TestTheEventSinkKeepsWhatTellsEventsApart(t *testing.T) {
	var out bytes.Buffer
	logger, _ := logging.New(logging.Options{Format: logging.FormatJSON, Writer: &out})
	sink := logging.EventSink(logger)

	record := func(e events.Event) map[string]any {
		t.Helper()
		out.Reset()
		sink.Handle(e)
		var r map[string]any
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatalf("not one JSON record: %q: %v", out.String(), err)
		}
		return r
	}

	plan := record(events.Plan("op_1", domain.OpTypeApply, []events.PlanStep{
		{ID: "render-configuration", WillRun: true, Diff: "+password=hunter2"},
		{ID: "pull-images", WillRun: false, Reason: "already present"},
		{ID: "start-services", WillRun: true},
	}))
	for key, want := range map[string]any{
		"dry_run": true, "operation_type": "apply",
		"plan_run": "render-configuration,start-services", "plan_skip": "pull-images",
	} {
		if plan[key] != want {
			t.Errorf("plan %s = %v, want %v", key, plan[key], want)
		}
	}
	if bytes.Contains(out.Bytes(), []byte("hunter2")) {
		t.Errorf("a step's diff reached the log: %s", out.String())
	}

	check := record(events.Check(events.CheckResult{ID: "backup.freshness", Status: events.CheckWarn}))
	if check["check_id"] != "backup.freshness" || check["check_status"] != "warn" {
		t.Errorf("a check's id and status were dropped: %v", check)
	}

	done := record(events.DoctorFinished("demo", []events.CheckResult{
		{ID: "backup.freshness", Status: events.CheckWarn},
		{ID: "system.units", Status: events.CheckFail},
	}))
	if done["checks"] != "backup.freshness=warn,system.units=fail" {
		t.Errorf("doctor's not-ok checks are not fields: %v", done)
	}
}
