package ops

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// ConfigEntry is one parameter as an operator sees it.
type ConfigEntry struct {
	Name        string               `json:"name"`
	Type        domain.ParameterType `json:"type"`
	Value       string               `json:"value"`
	Default     *string              `json:"default,omitempty"`
	Description string               `json:"description,omitempty"`

	// Source is where Value came from: "installation" when the operator
	// set it, "release" when it is the declared default.
	Source string `json:"source"`

	Values   []string `json:"values,omitempty"`
	Services []string `json:"services,omitempty"`
}

// ConfigReport is the whole parameter surface of an installation.
type ConfigReport struct {
	Product    string        `json:"product"`
	Release    string        `json:"release"`
	Parameters []ConfigEntry `json:"parameters"`

	// Stale are recorded values the current release no longer declares.
	//
	// Reported rather than refused: dropping a parameter is the vendor's
	// decision, and blocking every command over one helps nobody. They are
	// what `config unset` exists to clear.
	Stale []string `json:"stale,omitempty"`

	// Pending is what an authority's document gave the release the channel
	// staged, which the next update to a release declaring them takes (RFC
	// 0058 §5.4). Nil when there is none.
	Pending *ConfigPending `json:"pending,omitempty"`
}

// ConfigPending is the values waiting for a release, with the release they
// were checked against.
type ConfigPending struct {
	Release    string               `json:"release"`
	Parameters []ConfigPendingValue `json:"parameters"`
}

// ConfigPendingValue is one of them, shown as `config list` shows a value.
type ConfigPendingValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ConfigList reads the effective parameters. Read-only: no lock, no journal.
func ConfigList(ctx context.Context, d *Deps) (ConfigReport, error) {
	inst, rel, err := d.currentInstallationAndRelease(ctx)
	if err != nil {
		return ConfigReport{}, err
	}

	out := ConfigReport{Product: inst.Product, Release: rel.Version().String()}

	for _, name := range sortedNames(rel.Manifest.Parameters) {
		spec := rel.Manifest.Parameters[name]

		// The default parsed too, as delivery parses it: a text default
		// written as a `|` block ends in a newline the deployment never
		// sees (RFC 0054 decision 10). An invalid one is refused when the
		// release loads.
		var def *string
		value, source := "", "release"
		if spec.Default != nil {
			value = *spec.Default
			if parsed, err := spec.Parse(value); err == nil {
				value = parsed
			}
			def = new(value)
		}
		if set, ok := inst.Parameters[name]; ok {
			// Parsed rather than echoed, so `list` shows what the
			// deployment will actually receive.
			parsed, err := spec.Parse(set)
			if err != nil {
				return ConfigReport{}, domain.RefusedParameterValue(err, name, spec)
			}
			value, source = parsed, "installation"
		}

		out.Parameters = append(out.Parameters, ConfigEntry{
			Name: name, Type: spec.Type, Value: value, Default: def,
			Description: spec.Description, Source: source,
			Values: spec.Values, Services: spec.Services,
		})
	}

	for name := range inst.Parameters {
		if _, declared := rel.Manifest.Parameters[name]; !declared {
			out.Stale = append(out.Stale, name)
		}
	}
	sort.Strings(out.Stale)

	if inst.Pending != nil {
		out.Pending = &ConfigPending{Release: inst.Pending.Release.String()}
		for _, name := range sortedStrings(slices.Collect(maps.Keys(inst.Pending.Parameters))) {
			out.Pending.Parameters = append(out.Pending.Parameters,
				ConfigPendingValue{Name: name, Value: inst.Pending.Parameters[name]})
		}
	}
	return out, nil
}

// ConfigGet reads one parameter.
func ConfigGet(ctx context.Context, d *Deps, name string) (ConfigEntry, error) {
	report, err := ConfigList(ctx, d)
	if err != nil {
		return ConfigEntry{}, err
	}
	for _, entry := range report.Parameters {
		if entry.Name == name {
			return entry, nil
		}
	}
	return ConfigEntry{}, undeclared(name, report)
}

// ConfigSetOptions is a change to the recorded parameters.
type ConfigSetOptions struct {
	Options

	// Set are the values to record, as given by the operator.
	Set map[string]string

	// Unset are the names to return to the release's default.
	Unset []string
}

// ConfigSet records new parameter values and makes the deployment match them.
//
// An engine operation rather than a file edit: it takes the deployment lock,
// plans under --dry-run, journals before and after each step, and unwinds what
// it changed if a step fails. A parameter change alters what is running, so it
// gets the same treatment as anything else that does.
//
// It is `config apply` with one entry (RFC 0056 decision 14), so it runs the
// release's health checks after the re-create, as a change to several names
// does, and a failing check undoes it.
//
// The last of RFC 0025 §4.1's five operations to attest, and the one an audit
// reads most often: a parameter change alters what the deployment *is*
// without moving a version, so nothing else in the record would show it
// happened. It moves no version, so it carries no from_version and joins no
// chain -- exactly like `apply`, and for the same reason.
func ConfigSet(ctx context.Context, d *Deps, opts ConfigSetOptions) (Result, error) {
	if len(opts.Set) == 0 && len(opts.Unset) == 0 {
		return Result{}, domain.Usage("nothing to change").
			WithHint("pass name=value to set one, or `config unset <name>` to clear one")
	}

	run, err := d.runChange(ctx, opts.Options, ConfigChange{
		Parameters: opts.Set,
		Unset:      ConfigChangeUnset{Parameters: opts.Unset},
	}, changeExtras{})
	if err == nil && run.noChange {
		return Result{Summary: "no change: every value already matches"}, nil
	}
	if run.record.ID == "" && err != nil {
		return Result{}, err
	}

	out := Result{Record: run.record, Facts: run.facts}
	// Only for a change that ran: the summary is printed with the error too,
	// and one that failed or was undone re-created nothing it could claim, nor
	// recorded the values it would have.
	if err == nil {
		// Not running, nothing is filtered: the declared services are what
		// the next `apply` re-creates.
		services := run.services
		if !run.running {
			services = run.declared
		}
		out.Summary = configSummary(
			summaryNames(run.rel, run.before.Parameters, run.after.Parameters, run.names.parameterNames()),
			services, run.declared, opts.DryRun, run.running, run.stopped)
		out.Data = run.after.Parameters
	}
	return out, err
}

// attestConfig files the statement for a `config` operation that rendered the
// configuration: a parameter change, or a domain change (RFC 0042).
func attestConfig(
	ctx context.Context, d *Deps, rec domain.OperationRecord,
	before domain.Installation, rel domain.Release, st *engine.State, desired *domain.AttestedDesiredState,
) {
	// The record is read for one field -- the scheme the installed
	// release came from -- and a failure to read it must not cost
	// the statement.
	//
	// It used to: the error was swallowed and nothing was filed,
	// which meant a state-read blip turned one of the five
	// operations RFC 0025 requires a record for into a silent gap.
	// A statement whose source_scheme is absent is a smaller loss
	// than no statement at all, and the operator is told which.
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		d.warnf("attesting the configuration change without the release record: %s",
			domain.AsError(err).Message)
		current = domain.ReleaseRecord{}
	}
	in := attestationInputs(attestedParameters(ctx, d, before), rel, current,
		domain.Version{}, renderedConfigFor(st))
	in.DesiredState = desired
	emitAttestation(ctx, d, rec, in)
}

// attestedParameters is the parameter set as it actually stands now.
//
// Re-read rather than assumed, and this is the one operation where the
// difference is the point: a config statement's whole subject is the parameter
// set, so recording the values the operation *intended* would make the one
// statement about configuration the one most likely to describe something that
// is not there. A compensated failure has already put the previous set back,
// and a compensation that itself failed has left the new one.
//
// The pre-operation copy is the fallback, because a statement carrying slightly
// stale parameter names is better than no statement at all -- the names are the
// least load-bearing field in it, and the digest beside them is taken over what
// was rendered either way.
func attestedParameters(ctx context.Context, d *Deps, before domain.Installation) domain.Installation {
	if now, err := d.State.LoadInstallation(ctx); err == nil {
		return now
	}
	return before
}

// mergeParameters applies the requested changes and validates the outcome.
//
// Validated as a whole rather than per value: the recorded set is what every
// later operation resolves, so a change must leave it entirely valid, not
// merely add a valid entry to an invalid set.
func mergeParameters(
	inst domain.Installation, rel domain.Release, opts ConfigSetOptions,
) (map[string]string, []string, error) {
	next := make(map[string]string, len(inst.Parameters)+len(opts.Set))
	for name, value := range inst.Parameters {
		next[name] = value
	}

	var changed []string

	// Whether this command removes only values the release no longer
	// declares; the check for missing values below depends on it.
	clearsOnlyStale := len(opts.Set) == 0

	for _, name := range opts.Unset {
		// A name the release does not declare and nothing recorded is a
		// typo, and "unset" would report a change that never named
		// anything. A recorded name the release no longer declares is
		// stale, and unsetting it below is how it is cleared. Asked of
		// the record as it was, so naming a stale value twice is not a
		// typo the second time.
		_, declared := rel.Manifest.Parameters[name]
		if _, wasRecorded := inst.Parameters[name]; !declared && !wasRecorded {
			return nil, nil, undeclaredIn(name, rel)
		}
		if _, recorded := next[name]; !recorded {
			// Not an error: unsetting something already at its
			// default is what the operator asked for, and it holds.
			continue
		}
		if declared {
			clearsOnlyStale = false
		}
		delete(next, name)
		changed = append(changed, name)
	}

	for name, raw := range opts.Set {
		spec, declared := rel.Manifest.Parameters[name]
		if !declared {
			return nil, nil, undeclaredIn(name, rel)
		}
		value, err := spec.Parse(raw)
		if err != nil {
			return nil, nil, domain.RefusedParameterValue(err, name, spec)
		}
		if current, ok := next[name]; ok && current == value {
			continue
		}
		next[name] = value
		changed = append(changed, name)
	}

	// The whole recorded set must resolve, so a stale value left by an
	// earlier release surfaces here rather than at the next apply.
	if _, err := domain.ResolveParameters(rel.Manifest.Parameters, next); err != nil {
		return nil, nil, err
	}

	// A declaration with no default is the manifest saying "you must choose
	// this", and a `config unset` of one would leave the deployment with no
	// value for it -- resolvable, because an absent value resolves as empty,
	// and wrong. This is the other command that can be told a value, so it
	// is the other command that refuses.
	//
	// Not over a command that only clears stale values: that takes no value
	// any declared parameter had, and it is the remedy `config list` names.
	// Refused, a stale value beside a missing one -- what a rollback that
	// fails after moving its pointer leaves -- refused every command, each
	// `set` over the stale value and its `unset` over the missing one.
	if missing := domain.MissingValues(rel.Manifest.Parameters, next); len(missing) > 0 && !clearsOnlyStale {
		return nil, nil, domain.Usage(
			"release %s declares no default for %s, so it cannot be left unset",
			rel.Version(), strings.Join(missing, ", ")).
			WithHint("give it a value with `morzer config set %s=<value>`", missing[0])
	}

	sort.Strings(changed)
	return next, changed, nil
}

// stepRecordSettings is stepRecordParameters for a setting change, named for
// what it records.
func stepRecordSettings(d *Deps, previous, updated domain.Installation) engine.Step {
	step := stepRecordParameters(d, previous, updated)
	step.ID, step.Description = "record-settings", "record settings"
	return step
}

// stepRecordParameters writes the new set, and puts the old one back if a
// later step fails.
func stepRecordParameters(d *Deps, previous, updated domain.Installation) engine.Step {
	return engine.Step{
		ID:          "record-parameters",
		Description: "record parameters",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			return d.saveInstallation(ctx, updated)
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			return d.saveInstallation(ctx, previous)
		},
	}
}

// stepRecreateServices brings the affected services up with the new values.
//
// Up, not Restart -- and this is the whole reason the step exists. `docker
// compose restart` restarts the *existing* containers, and a published port is
// baked into a container at creation: restarting after changing a port leaves
// the old mapping in place and reports success. Only `up` re-creates.
//
// Secret rotation legitimately uses Restart, because a secret reaches a
// container as a mounted file and restarting re-reads it. A parameter reaches
// it as part of the container's definition, so the container has to be
// replaced.
//
// Forced, because a value can also reach a service only through a rendered
// file bind-mounted into it: the definition does not change, and a plain `up`
// leaves the container running with the old contents (#239).
//
// previous is the installation before the change, which the undo re-creates
// with.
func stepRecreateServices(
	d *Deps, previous, inst domain.Installation, rel domain.Release, services []string,
) engine.Step {
	return engine.Step{
		ID:          "recreate-services",
		Description: "re-create " + strings.Join(services, ", "),
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     10 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			if err := d.refuseProfilesOffPlatform(inst, rel, nil); err != nil {
				st.Set(keyRecreateRefused, true)
				return err
			}
			if err := d.refuseEnvOverrides(ctx, inst, rel); err != nil {
				st.Set(keyRecreateRefused, true)
				return err
			}
			cfg, err := d.runtimeConfig(rel, inst, nil)
			if err != nil {
				return err
			}
			if err := d.refuseForeignAttachments(ctx, st, cfg, services); err != nil {
				st.Set(keyRecreateRefused, true)
				return err
			}
			return d.recreate(ctx, inst, rel, services, false)
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			// The engine undoes the failed step first, so neither the
			// recorded values nor the rendered files are back yet: a
			// forced re-create now would mount the new files. The files
			// go back here, and the services with the old values -- unless
			// the refusal stopped the step before it touched a service,
			// whose re-create would start what it refused.
			if err := restoreConfigBackups(st, false); err != nil {
				return err
			}
			if _, refused := st.Get(keyRecreateRefused); refused {
				return nil
			}
			// Reconnected first: a change that failed half-way may have
			// left a container disconnected from a network the old values
			// re-create again, and the daemon refuses to disconnect it
			// twice (#474).
			return d.recreate(ctx, previous, rel, services, true)
		},
	}
}

// keyRecreateRefused is set when recreate-services refused a selection this
// platform does not run before it re-created anything.
const keyRecreateRefused = "recreate-refused"

func (d *Deps) recreate(
	ctx context.Context, inst domain.Installation, rel domain.Release, services []string, reconnect bool,
) error {
	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return err
	}
	return d.up(ctx, cfg, ports.UpOptions{
		Services: services, Wait: true, WaitTimeout: 5 * time.Minute, ForceRecreate: true,
		Reconnect: reconnect,
	})
}

// affectedServices is every service the changed parameters declare.
func affectedServices(rel domain.Release, changed []string) []string {
	seen := map[string]bool{}
	var out []string

	for _, name := range changed {
		for _, svc := range rel.Manifest.Parameters[name].Services {
			if !seen[svc] {
				seen[svc] = true
				out = append(out, svc)
			}
		}
	}
	sort.Strings(out)
	return out
}

// summaryNames are the changed parameters as the summary names them: a text
// parameter with its line counts before and after, `rules (42 → 44 lines)`
// (RFC 0054 §5.5), the rest by name.
func summaryNames(rel domain.Release, before, after map[string]string, changed []string) []string {
	out := make([]string, len(changed))
	for i, name := range changed {
		out[i] = name
		if spec, ok := rel.Manifest.Parameters[name]; ok && spec.Type == domain.ParamText {
			out[i] = fmt.Sprintf("%s (%d → %d lines)", name,
				domain.LineCount(effectiveValue(spec, before, name)),
				domain.LineCount(effectiveValue(spec, after, name)))
		}
	}
	return out
}

// effectiveValue is what a deployment receives for one parameter: the recorded
// value or the default, parsed.
func effectiveValue(spec domain.ParameterSpec, set map[string]string, name string) string {
	raw, ok := set[name]
	if !ok && spec.Default != nil {
		raw = *spec.Default
	}
	if value, err := spec.Parse(raw); err == nil {
		return value
	}
	return raw
}

// configSummary says what happened, in the tense it happened in.
//
// A plan that reports "re-created app" has told the operator something untrue
// about their deployment, and a change to a stopped deployment that reports the
// same has told them the containers are already running the new value.
// services are those re-created, declared every service the release says
// reads the change.
func configSummary(changed, services, declared []string, dryRun, running, stopped bool) string {
	names := strings.Join(changed, ", ")
	// `apply` is refused while an operator has the product stopped, so the
	// command that applies the change is the one that ends the stop.
	if stopped {
		if dryRun {
			return "would set " + names + "; it would take effect on `morzer start`"
		}
		return "set " + names + "; the product is stopped, so it takes effect on `morzer start`"
	}

	switch {
	case dryRun && len(services) > 0 && running:
		return "would set " + names + " and re-create " + strings.Join(services, ", ")
	case running && len(services) == 0 && len(declared) > 0:
		if dryRun {
			return "would set " + names + "; the services that read it are not in the active " +
				"profiles, so nothing would be re-created"
		}
		return "set " + names + "; the services that read it are not in the active profiles, " +
			"so nothing was re-created"
	case dryRun:
		return "would set " + names + "; it would take effect on the next `morzer apply`"
	case len(services) > 0 && running:
		return "set " + names + "; re-created " + strings.Join(services, ", ")
	case len(services) > 0:
		return "set " + names + "; nothing is running, so it takes effect on the next `morzer apply`"
	default:
		return "set " + names + "; the release declares no dependent services, " +
			"so it takes effect on the next `morzer apply`"
	}
}

// currentInstallationAndRelease loads what every config command needs.
func (d *Deps) currentInstallationAndRelease(ctx context.Context) (domain.Installation, domain.Release, error) {
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return domain.Installation{}, domain.Release{}, err
	}

	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return domain.Installation{}, domain.Release{}, err
	}
	if current.IsZero() {
		return domain.Installation{}, domain.Release{}, domain.InstallationError(nil,
			"no release is installed, so nothing declares any parameters").
			WithHint("install one with `morzer update <bundle>`")
	}

	// Verified as `apply` verifies it: `config set` renders from this tree
	// and `config diff` compares against it.
	rel, err := d.resolveCurrentRelease(ctx, current)
	if err != nil {
		return domain.Installation{}, domain.Release{}, err
	}
	return inst, rel, nil
}

func undeclared(name string, report ConfigReport) error {
	declared := make([]string, len(report.Parameters))
	for i, entry := range report.Parameters {
		declared[i] = entry.Name
	}
	return notDeclared(name, declared)
}

func undeclaredIn(name string, rel domain.Release) error {
	return notDeclared(name, sortedNames(rel.Manifest.Parameters))
}

func notDeclared(name string, declared []string) error {
	err := domain.ValidationError(nil, "the release declares no parameter %q", name)
	if len(declared) == 0 {
		return err.WithHint("this release declares no parameters at all")
	}
	return err.WithHint("it declares: %s", strings.Join(declared, ", "))
}

func sortedNames(m map[string]domain.ParameterSpec) []string {
	out := slices.Sorted(maps.Keys(m))
	return out
}
