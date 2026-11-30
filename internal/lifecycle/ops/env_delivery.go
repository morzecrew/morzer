package ops

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// CheckEnvDelivery refuses a configuration in which a variable an `env`
// secret delivers would reach its container with any value but the secret's
// (RFC 0067). An `environment:` entry, a later env file, an inherited service
// or a unit's `Environment=` can each set it over the env file, and the
// runtime's own resolution is the one that decides, whatever the files look
// like to `release verify`.
//
// Only digests are compared: the runtime's values never leave its adapter,
// and the secrets' are digested here and dropped. A service the resolved
// configuration does not run, as one behind an inactive profile, is not
// checked.
func (d *Deps) CheckEnvDelivery(ctx context.Context, schema domain.SecretSchema, rendered ports.Rendered) error {
	byService := schema.EnvByService()
	if len(byService) == 0 {
		return nil
	}
	set, err := d.Secrets.Load(ctx)
	if err != nil {
		return err
	}
	var problems, unset []string
	overridden := false
	for _, service := range slices.Sorted(maps.Keys(byService)) {
		env, resolved := rendered.Environment[service]
		if !resolved && !slices.Contains(rendered.Services, service) {
			continue
		}
		got := map[string]ports.ResolvedVariable{}
		for _, v := range env {
			got[v.Name] = v
		}
		for _, decl := range byService[service] {
			value, ok := set.Get(decl.Name)
			if !ok || value.IsEmpty() {
				// An optional secret that is unset delivers nothing, and
				// the image's own default applies (RFC 0064 row 10). A
				// required one is not rendered without a value, so its env
				// file still holds the value it had (#471).
				if decl.Required {
					problems = append(problems, fmt.Sprintf(
						"%s would get %s from a stale env file: secret %s is required and has no value",
						service, decl.Env, decl.Name))
					if !slices.Contains(unset, decl.Name) {
						unset = append(unset, decl.Name)
					}
				}
				continue
			}
			want := ports.ResolvedVariable{Digest: sha256.Sum256([]byte(value.Reveal()))}
			v, ok := got[decl.Env]
			overridden = overridden || !ok || v.Bare || v.Digest != want.Digest
			switch {
			case !ok:
				problems = append(problems, fmt.Sprintf(
					"%s gets no %s, which secret %s is delivered as", service, decl.Env, decl.Name))
			case v.Bare:
				problems = append(problems, fmt.Sprintf(
					"%s takes %s from the runtime's own environment, not from secret %s",
					service, decl.Env, decl.Name))
			case v.Digest != want.Digest:
				problems = append(problems, fmt.Sprintf(
					"%s gets %s with another value than secret %s (fingerprint %s, the secret's %s)",
					service, decl.Env, decl.Name, v.Fingerprint(), want.Fingerprint()))
			}
		}
	}
	if len(problems) == 0 {
		return nil
	}
	var hints []string
	if overridden {
		hints = append(hints, "an `environment:` entry, a later env file, an inherited service or a "+
			"unit's `Environment=` sets the variable over the env file; remove it")
	}
	for _, name := range unset {
		hints = append(hints, fmt.Sprintf("store a value with `morzer secret set %s`", name))
	}
	return domain.ValidationError(nil,
		"the runtime would not hand these services their secrets:\n  - %s",
		strings.Join(problems, "\n  - ")).
		WithHint("%s", strings.Join(hints, "; "))
}

// validateEnvDelivery is CheckEnvDelivery for a path that has not validated
// the runtime's configuration itself, as a re-create after a parameter or a
// secret changed. It validates only for an installation with an env file, so
// every other one runs nothing new.
func (d *Deps) validateEnvDelivery(ctx context.Context, rel domain.Release, cfg ports.RuntimeConfig) error {
	if len(cfg.EnvFiles) == 0 {
		return nil
	}
	rendered, err := d.Runtime.Validate(ctx, cfg)
	if err != nil {
		return err
	}
	return d.checkEnvDeliveryOf(ctx, rel, cfg, rendered)
}

// checkEnvDeliveryOf is CheckEnvDelivery against the release's own schema,
// for a configuration already validated. An installation with no env file has
// nothing to check and loads nothing.
func (d *Deps) checkEnvDeliveryOf(
	ctx context.Context, rel domain.Release, cfg ports.RuntimeConfig, rendered ports.Rendered,
) error {
	if len(cfg.EnvFiles) == 0 {
		return nil
	}
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		return err
	}
	return d.CheckEnvDelivery(ctx, schema, rendered)
}

// refuseEnvOverrides is validateEnvDelivery for a re-create of inst, before
// it touches a service. A compensation's re-create of what ran before is not
// checked: it passed when it was applied, and refusing it leaves the product
// down.
func (d *Deps) refuseEnvOverrides(ctx context.Context, inst domain.Installation, rel domain.Release) error {
	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return err
	}
	return d.validateEnvDelivery(ctx, rel, cfg)
}

// checkEnvDelivered is CheckEnvDelivery for the installed release, as the
// runtime resolves its configuration now (RFC 0067 decision 3).
func (d *Deps) checkEnvDelivered(inst domain.Installation, rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "secrets.env-delivered",
		Category:    preflight.CategorySecrets,
		Description: "every secret delivered as a variable reaches its service",
		// A service running on something else in place of its secret is
		// a failure, not a caution.
		Fatal: true,
		Run: func(ctx context.Context) events.CheckResult {
			cfg, err := d.runtimeConfig(rel, inst, nil)
			if err != nil {
				return preflight.Warn("", "cannot resolve the project: %s", domain.AsError(err).Message)
			}
			if len(cfg.EnvFiles) == 0 {
				return preflight.OK("no secret is delivered as a variable")
			}
			rendered, err := d.Runtime.Validate(ctx, cfg)
			if err != nil {
				// A configuration the runtime refuses is what this check is
				// about; a runtime that cannot answer only leaves it unknown.
				e := domain.AsError(err)
				if errors.Is(err, domain.ErrValidation) {
					return preflight.Fail(e.Hint, "%s", e.Message)
				}
				return preflight.Warn("", "cannot resolve the runtime's configuration: %s", e.Message)
			}
			if err := d.checkEnvDeliveryOf(ctx, rel, cfg, rendered); err != nil {
				e := domain.AsError(err)
				return preflight.Fail(e.Hint, "%s", e.Message)
			}
			return preflight.OK("%d service(s) receive their secrets as variables", len(cfg.EnvFiles))
		},
	}
}
