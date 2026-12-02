package jsonout_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/ui/jsonout"
)

// `--json` is a machine contract: stdout carries exactly one object, narration
// goes to stderr, and the exit code in the envelope matches the process's. A
// consumer that has to tolerate a stray line on stdout is a consumer nobody
// writes.

func TestTheEnvelopeIsExactlyOneObjectOnStdout(t *testing.T) {
	var out, stream bytes.Buffer
	p := jsonout.New(jsonout.Options{
		Out: &out, EventStream: &stream, IncludeEvents: true,
		ManagerVersion: "1.2.0", APIVersions: []string{"selfhost/v1alpha1"},
	})

	// Events arrive while the operation runs and must not reach stdout.
	p.Handle(events.OperationStarted("op_01", domain.OpTypeApply, "apply", []string{"one"}, false))
	p.Handle(events.Message(events.LevelWarn, "a warning"))

	if err := p.Write("morzer apply", map[string]string{"k": "v"}, nil, nil); err != nil {
		t.Fatalf("Write: %v", err)
	}

	dec := json.NewDecoder(strings.NewReader(out.String()))
	var env map[string]any
	if err := dec.Decode(&env); err != nil {
		t.Fatalf("stdout is not a JSON object: %v\n%s", err, out.String())
	}
	if dec.More() {
		t.Fatalf("stdout carries more than one value:\n%s", out.String())
	}

	if env["ok"] != true || env["command"] != "morzer apply" {
		t.Errorf("envelope = %v", env)
	}
	if env["manager_version"] != "1.2.0" {
		t.Errorf("the manager version is missing: %v", env["manager_version"])
	}

	// The event stream is a separate channel, and it carried the narration
	// as JSONL for anything watching live.
	if stream.Len() == 0 {
		t.Error("events were requested but nothing was streamed")
	}

	// Under --verbose the events are also *inside* the envelope. That is
	// the point of the flag; what must never happen is a second value on
	// stdout, which the single-object check above is what guards.
	collected, ok := env["events"].([]any)
	if !ok || len(collected) != 2 {
		t.Errorf("the envelope carries %v events, want the two that were handled", env["events"])
	}
}

func TestAFailureIsStillExactlyOneObject(t *testing.T) {
	var out bytes.Buffer
	p := jsonout.New(jsonout.Options{Out: &out, ManagerVersion: "1.2.0"})

	failure := domain.HealthError(nil, "api did not become healthy").
		WithHint("check `docker compose logs api`")

	if err := p.Write("morzer apply", nil, nil, failure); err != nil {
		t.Fatalf("Write: %v", err)
	}

	var env map[string]any
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("a failing run did not produce an object: %v\n%s", err, out.String())
	}
	if env["ok"] != false {
		t.Error("a failure was reported ok")
	}

	// The exit code is in the envelope so a consumer reading only stdout
	// does not have to also capture the process status.
	code, ok := env["exit_code"].(float64)
	if !ok || int(code) != domain.ExitCode(failure) {
		t.Errorf("exit_code = %v, want %d", env["exit_code"], domain.ExitCode(failure))
	}

	errObj, ok := env["error"].(map[string]any)
	if !ok {
		t.Fatalf("the error is not an object: %v", env["error"])
	}
	// The hint is the actionable half, and is what a consumer surfaces to a
	// human. Dropping it makes the envelope strictly less useful than the
	// text output.
	if errObj["hint"] == nil || errObj["message"] == nil {
		t.Errorf("the error carries no message or hint: %v", errObj)
	}
}

func TestEventsAreOmittedUnlessAskedFor(t *testing.T) {
	var out bytes.Buffer
	p := jsonout.New(jsonout.Options{Out: &out})

	p.Handle(events.Message(events.LevelInfo, "narration"))
	if err := p.Write("morzer status", nil, nil, nil); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(out.String(), "narration") {
		t.Errorf("events appeared without --verbose:\n%s", out.String())
	}
}

func TestTheOperationRecordTravelsInTheEnvelope(t *testing.T) {
	var out bytes.Buffer
	p := jsonout.New(jsonout.Options{Out: &out})

	rec := domain.OperationRecord{ID: "op_01", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded}
	if err := p.Write("morzer update", nil, &rec, nil); err != nil {
		t.Fatal(err)
	}

	var env map[string]any
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	op, ok := env["operation"].(map[string]any)
	if !ok {
		t.Fatalf("the operation record is missing: %v", env)
	}
	// The id is what an operator passes to --resume and looks up in the
	// journal, so it has to survive.
	if op["id"] != "op_01" {
		t.Errorf("operation.id = %v", op["id"])
	}
}

// An empty listing is `[]`, never `null`. Lists come back from a dozen ports as
// nil when there is nothing in them, and a consumer iterating `.data` should
// not need a second branch for the case where nothing exists yet.
func TestAnEmptyListingIsAnEmptyArray(t *testing.T) {
	var out bytes.Buffer
	p := jsonout.New(jsonout.Options{Out: &out})

	var none []string
	if err := p.Write("backup list", none, nil, nil); err != nil {
		t.Fatal(err)
	}

	var env map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, out.String())
	}
	if got := string(env["data"]); got != "[]" {
		t.Errorf("data is %s, want []", got)
	}
}

// declared is zero until it is marked, whatever it holds.
type declared struct {
	Marked bool     `json:"marked"`
	Names  []string `json:"names"`
}

func (d declared) IsZero() bool { return !d.Marked }

// TestAnEmptyListAnywhereInTheDataIsAnEmptyArray. Only `data` itself was
// covered, so a report holding a list -- `release prune`'s `removed` -- still
// said `null` for nothing removed. Every depth a report can put a list at,
// and the values that must come through untouched beside them.
func TestAnEmptyListAnywhereInTheDataIsAnEmptyArray(t *testing.T) {
	type inner struct {
		Names []string `json:"names"`
	}
	type assessment struct {
		OK      bool     `json:"ok"`
		Reasons []string `json:"reasons,omitempty"`
	}
	type report struct {
		Removed  []string            `json:"removed"`
		Nested   inner               `json:"nested"`
		Pointer  *inner              `json:"pointer"`
		Absent   *inner              `json:"absent"`
		ByName   map[string][]string `json:"by_name"`
		NoMap    map[string]string   `json:"no_map"`
		Rows     []inner             `json:"rows"`
		Any      any                 `json:"any"`
		Raw      []byte              `json:"raw"`
		Message  json.RawMessage     `json:"message"`
		Omitted  []string            `json:"omitted,omitempty"`
		Kept     []string            `json:"kept"`
		internal []string
		// omitzero leaves out a zero value, and a nil list is what makes
		// these zero: made empty, they would be written.
		Unset    assessment `json:"unset,omitzero"`
		Optional []string   `json:"optional,omitzero"`
		Set      assessment `json:"set,omitzero"`
		// Zero by its own IsZero, as encoding/json judges it, though not
		// by its fields.
		Declared declared `json:"declared,omitzero"`
		Pair     [2]inner `json:"pair"`
		None     any      `json:"none"`
	}
	in := &report{
		Pointer:  &inner{},
		ByName:   map[string][]string{"a": nil},
		Rows:     []inner{{}},
		Any:      inner{},
		Kept:     []string{"x"},
		internal: []string{"private"},
		Set:      assessment{OK: true},
		Declared: declared{Names: []string{"ignored"}},
	}

	var out bytes.Buffer
	p := jsonout.New(jsonout.Options{Out: &out})
	if err := p.Write("release prune", in, nil, nil); err != nil {
		t.Fatal(err)
	}

	var env struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, out.String())
	}
	for field, want := range map[string]string{
		"removed": `[]`,
		"nested":  `{"names":[]}`,
		"pointer": `{"names":[]}`,
		"absent":  `null`,
		"by_name": `{"a":[]}`,
		"no_map":  `null`,
		"rows":    `[{"names":[]}]`,
		"any":     `{"names":[]}`,
		"raw":     `null`,
		"message": `null`,
		"kept":    `["x"]`,
		"set":     `{"ok":true}`,
		"pair":    `[{"names":[]},{"names":[]}]`,
		"none":    `null`,
	} {
		var compact bytes.Buffer
		if err := json.Compact(&compact, env.Data[field]); err != nil {
			t.Fatalf("%s: %v", field, err)
		}
		if got := compact.String(); got != want {
			t.Errorf("%s is %s, want %s", field, got, want)
		}
	}
	for _, field := range []string{"omitted", "unset", "optional", "declared"} {
		if _, ok := env.Data[field]; ok {
			t.Errorf("%s was written; a field its tag omits when zero should still be left out", field)
		}
	}

	// The caller's value is read, never rewritten.
	if in.Removed != nil || in.Pointer.Names != nil || in.ByName["a"] != nil || len(in.internal) != 1 {
		t.Error("the data passed in was modified")
	}
}

// The envelope names the proxy that carried the last request to a target, and
// none when the last request went directly (#492).
func TestTheEnvelopeNamesTheProxyOfTheLastRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		positions []int
		want      any
	}{
		"through the second proxy":  {[]int{1, 2}, float64(2)},
		"directly after a proxy":    {[]int{2, 0}, nil},
		"through a proxy, directly": {[]int{0, 1}, float64(1)},
		"no request":                {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			p := jsonout.New(jsonout.Options{Out: &out})
			for _, position := range tc.positions {
				p.Proxied(position)
			}
			if err := p.Write("morzer state ls", nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			var envelope map[string]any
			if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			got, present := envelope["proxy"]
			if (tc.want == nil && present) || (tc.want != nil && (!present || got != tc.want)) {
				t.Errorf("proxy is %v (present %v), want %v:\n%s", got, present, tc.want, out.String())
			}
		})
	}
}
