package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/jsonout"
)

// envelopeAfter is the envelope a command writes once it finished with result.
func envelopeAfter(t *testing.T, result ops.Result) map[string]any {
	t.Helper()
	var out bytes.Buffer
	app := &App{Stream: ui.Streams{Out: &out, Err: &bytes.Buffer{}}}
	app.json = jsonout.New(jsonout.Options{Out: &out})
	app.finish(result)
	if err := app.json.Write("morzer apply", app.jsonData, app.jsonRecord, nil); err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	return env
}

// The facts run that followed an operation is in its envelope, as the run's
// outcome and no more (#490).
func TestTheFactsRunTravelsInTheEnvelope(t *testing.T) {
	rec := domain.OperationRecord{ID: "op_01", Type: domain.OpTypeApply, Status: domain.StatusSucceeded}
	env := envelopeAfter(t, ops.Result{Record: rec, Facts: &ops.FactsRun{
		Ran: true, Ms: 1200, Problem: "the facts task exited 3",
	}})
	facts, ok := env["facts"].(map[string]any)
	if !ok {
		t.Fatalf("the envelope has no facts: %v", env)
	}
	want := map[string]any{"ran": true, "ok": false, "ms": float64(1200), "problem": "the facts task exited 3"}
	for k, v := range want {
		if facts[k] != v {
			t.Errorf("facts.%s = %v, want %v", k, facts[k], v)
		}
	}
	if len(facts) != len(want) {
		t.Errorf("facts carries more than its outcome: %v", facts)
	}

	if env := envelopeAfter(t, ops.Result{Record: rec}); env["facts"] != nil {
		t.Errorf("an operation with no facts run says one: %v", env["facts"])
	}
}

// A run that went well still has all four fields, problem empty (#496).
func TestASuccessfulFactsRunHasAllFourFields(t *testing.T) {
	rec := domain.OperationRecord{ID: "op_01", Type: domain.OpTypeApply, Status: domain.StatusSucceeded}
	env := envelopeAfter(t, ops.Result{Record: rec, Facts: &ops.FactsRun{Ran: true, OK: true, Ms: 40}})
	facts, ok := env["facts"].(map[string]any)
	if !ok {
		t.Fatalf("the envelope has no facts: %v", env)
	}
	want := map[string]any{"ran": true, "ok": true, "ms": float64(40), "problem": ""}
	for k, v := range want {
		if got, present := facts[k]; !present || got != v {
			t.Errorf("facts.%s = %v (present %v), want %v", k, got, present, v)
		}
	}
	if len(facts) != len(want) {
		t.Errorf("facts carries more than its outcome: %v", facts)
	}
}

// sync now's envelope carries the facts run its document's change was followed
// by, beside the report and not inside it (#496).
func TestSyncNowCarriesItsFactsRun(t *testing.T) {
	res, err := syncNowResult(ops.SyncReport{
		Result: domain.SyncOK, Serial: 100, OperationID: "op_01",
		Facts: &ops.FactsRun{Ran: true, OK: true, Ms: 40},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := envelopeAfter(t, res)
	facts, ok := env["facts"].(map[string]any)
	if !ok || facts["ran"] != true {
		t.Fatalf("the envelope has no facts run: %v", env)
	}
	data, ok := env["data"].(map[string]any)
	if !ok {
		t.Fatalf("the envelope has no sync report: %v", env)
	}
	if data["facts"] != nil {
		t.Errorf("the report carries the run too: %v", data)
	}
}
