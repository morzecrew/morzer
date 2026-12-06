// Package gotemplate implements ports.Renderer over stdlib text/template.
//
// The renderer runs in strict mode: an unknown key is an error, never an empty
// string. A configuration file silently missing a value is the failure this
// rule exists to prevent -- the product starts, looks fine, and behaves
// wrongly until someone correlates an outage with a template typo.
package gotemplate

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name is the provider name.
const Name = "gotemplate"

type Renderer struct{}

func New() *Renderer { return &Renderer{} }

var _ ports.Renderer = (*Renderer)(nil)

// parse builds the template exactly as rendering will.
//
// Extracted so CheckSyntax and Render cannot construct it differently. A
// syntax check that parsed with a different function set or a different
// missingkey option would pass templates that then fail at install, which is
// the failure `release verify` exists to move earlier.
//
// id seeds the functions whose values derive from the installation (RFC
// 0065): the installation's own for a render, the synthetic one for a check.
func parse(name string, raw []byte, id string) (*template.Template, error) {
	tmpl, err := template.New(name).
		Funcs(funcs()).
		Funcs(derivedFuncs(id)).
		// missingkey=error is the whole point: without it, a reference
		// to a field that does not exist renders as "<no value>" and
		// ships to production.
		Option("missingkey=error").
		Parse(string(raw))
	if err != nil {
		return nil, domain.ValidationError(
			fmt.Errorf("%w: %w", domain.ErrTemplateSyntax, err),
			"template %s does not parse", name).
			WithHint("check the delimiters and function names in the template")
	}
	return tmpl, nil
}

// CheckSyntax reports whether a template parses, without rendering it.
//
// Parsing needs no installation, no parameters and no network, which is what
// makes it safe in the path a vendor runs on every commit. It is deliberately
// *only* parsing: a template that parses can still fail to render against a
// real context, and saying otherwise is the over-claim RFC 0013 exists to
// avoid.
func CheckSyntax(name string, raw []byte) error {
	_, err := parse(name, raw, syntheticInstallationID)
	return err
}

// Render executes a template against the documented context.
func (r *Renderer) Render(ctx context.Context, ref ports.TemplateRef, data ports.TemplateData) ([]byte, error) {
	raw, err := readTemplate(ref)
	if err != nil {
		return nil, err
	}

	tmpl, err := parse(ref.Name, raw, data.Installation.ID)
	if err != nil {
		return nil, err
	}

	view := newView(data)

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, view); err != nil {
		// The message carries where and what, because it is all an
		// operator is shown: the cause stays for the journal.
		return nil, domain.ValidationError(err, "%s does not render: %s",
			ref.Name, describe(ref.Name, err, view)).
			WithHint("%s", renderHint(err))
	}
	return buf.Bytes(), nil
}

// readTemplate reads a template through the release root.
//
// os.Root is the containment, and it is the kernel's rather than this package's:
// every path component is resolved inside the root, so a symlink pointing at
// /etc/shadow fails to open rather than being rendered into a configuration
// file the product then serves. The manifest's own path check refuses "../"
// spellings before this, but a symlink is not a spelling -- it is a file, and
// only an open can see it.
//
// This matters for directory-sourced bundles specifically. An archive is
// extracted, and extraction refuses symlinks outright; a directory handed to
// `morzer update ./bundle` is read where it lies.
func readTemplate(ref ports.TemplateRef) ([]byte, error) {
	if ref.Root == "" {
		return nil, domain.Internal(nil,
			"template %s was requested without a release root", ref.Name)
	}
	return ReadTemplate(ref.Root, ref.Name)
}

// ReadTemplate reads one template from inside a release root.
//
// Exported so `release verify` reads templates exactly as rendering does.
// os.Root refuses a symlink that leaves the bundle, and a verifier using
// os.ReadFile instead would follow one -- passing a bundle whose template is a
// symlink to a host file, which then fails at apply. Two readers with different
// containment is the same class of drift as two parsers with different function
// sets.
func ReadTemplate(rootDir, name string) ([]byte, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, domain.ValidationError(err, "cannot read the release at %s", rootDir)
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(filepath.ToSlash(filepath.Clean(name)))
	if err != nil {
		return nil, domain.ValidationError(err, "cannot read template %s", name).
			WithHint("the manifest names it relative to the release root, " +
				"and it must be a real file inside the bundle")
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, domain.ValidationError(err, "cannot read template %s", name)
	}
	return raw, nil
}

// renderHint turns Go's template errors into something an author can act on.
func renderHint(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "map has no entry for key"):
		return "the template referenced a key that the render context does not define. " +
			"Available top-level fields: " + strings.Join(ports.TemplateFields(), ", ")
	case strings.Contains(msg, "can't evaluate field"):
		return "the template referenced a field that does not exist on that type; " +
			"check the field name and its capitalisation"
	default:
		return "check the template against the documented render context"
	}
}

// view is what a template actually sees.
//
// It is a distinct type from ports.TemplateData so the template context is a
// deliberate, documented surface rather than whatever happens to be a field on
// an internal struct. Adding a field here is a contract change; adding one to
// an internal type is not.
type view struct {
	Installation installationView
	Release      ports.ReleaseInfo

	// Profiles is the effective selection, never nil, so `has` and
	// `range` need no guard. `.Profile` is the method below.
	Profiles []string
	Paths    ports.PathInfo

	// Secrets maps a secret name to the path of its rendered file.
	// Templates get references, never values: a config file in /etc must
	// not contain a credential.
	Secrets map[string]string

	Domains    []string
	Parameters domain.Parameters

	// Host is the platform and the architecture, and nothing else: the view
	// keeps machine identity out (RFC 0080 decision 8).
	Host ports.HostInfo
}

// installationView exposes what a template may read of the installation, which
// is deliberately less than the installation holds: identity and addressing,
// not policy, parameters or machine identity.
type installationView struct {
	ID       string
	Product  string
	Profiles []string
	Domains  []string

	// Domain is the canonical name, the overwhelmingly common case. Having
	// it saves every template writing `index .Installation.Domains 0`.
	Domain string
	URL    string

	// Runtime is the runtime the installation was created on, which never
	// changes; one from before schema 9 reads the one there was (RFC 0080
	// decision 2).
	Runtime string
}

// Profile is the effective profile when there is at most one, and fails the
// render with several (RFC 0053 decision 6).
func (v view) Profile() (string, error) {
	return ports.OneProfile(".Profile", v.Profiles)
}

// Profile is the recorded profile under the same rule as `.Profile`, so `eq
// .Installation.Profile "x"` cannot quietly be false under a selection holding
// x either.
func (v installationView) Profile() (string, error) {
	return ports.OneProfile(".Installation.Profile", v.Profiles)
}

func newView(d ports.TemplateData) view {
	domain0 := ""
	if len(d.Installation.Domains) > 0 {
		domain0 = d.Installation.Domains[0]
	}

	// Nil maps would make a lookup fail with a nil-map error rather than
	// the informative missingkey message.
	secrets := d.Secrets
	if secrets == nil {
		secrets = map[string]string{}
	}
	params := d.Parameters
	if params == nil {
		params = domain.Parameters{}
	}
	return view{
		Installation: installationView{
			ID:       d.Installation.ID,
			Product:  d.Installation.Product,
			Profiles: orEmpty(d.Installation.Profiles),
			Domains:  d.Installation.Domains,
			Domain:   domain0,
			URL:      d.Installation.PublicURL(),
			Runtime:  d.Installation.RuntimeName(),
		},
		Release:    d.Release,
		Profiles:   orEmpty(d.Profiles),
		Paths:      d.Paths,
		Secrets:    secrets,
		Domains:    d.Domains,
		Parameters: params,
		Host:       d.Host,
	}
}

// funcs is the template function set.
//
// It is deliberately small. sprig would add several hundred functions and a
// large dependency surface for a use case that renders configuration files;
// the spec allows it only "if templates genuinely need helpers". These are the
// ones a config template cannot reasonably do without.
func funcs() template.FuncMap {
	return template.FuncMap{
		// secretFile resolves a secret to its rendered path, failing
		// loudly when the secret is not declared. A template that
		// silently pointed at a nonexistent file would produce a
		// product that fails at startup with a file-not-found.
		"secretFile": func(secrets map[string]string, name string) (string, error) {
			path, ok := secrets[name]
			if !ok {
				return "", fmt.Errorf(
					"secret %q is not declared in the release secret schema%s",
					name, didYouMean(name, slices.Collect(maps.Keys(secrets))))
			}
			return path, nil
		},

		"default": func(fallback, value any) any {
			if isEmpty(value) {
				return fallback
			}
			return value
		},
		"required": func(message string, value any) (any, error) {
			if isEmpty(value) {
				return nil, fmt.Errorf("%s", message)
			}
			return value, nil
		},

		"join": strings.Join,
		// split is join's counterpart, so a list held in one parameter can
		// drive a range: `split "," .Parameters.servers`. Each item is
		// trimmed and an empty one dropped, so "a, b," is [a b] (#317).
		"split": func(sep, s string) ([]string, error) {
			if sep == "" {
				return nil, fmt.Errorf("split needs a separator")
			}
			out := []string{}
			for _, item := range strings.Split(s, sep) {
				if item = strings.TrimSpace(item); item != "" {
					out = append(out, item)
				}
			}
			return out, nil
		},
		"quote":    func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` },
		"upper":    strings.ToUpper,
		"lower":    strings.ToLower,
		"trim":     strings.TrimSpace,
		"contains": strings.Contains,
		// has is sprig's argument order: `has "xdns" .Profiles`.
		"has":     func(needle string, haystack []string) bool { return slices.Contains(haystack, needle) },
		"replace": strings.ReplaceAll,
		// lines splits a text parameter for a range, and an empty value
		// is no lines, not one empty one (RFC 0054 decision 6).
		"lines": func(s string) []string {
			if s == "" {
				return []string{}
			}
			return strings.Split(s, "\n")
		},

		"indent": func(spaces int, s string) string {
			pad := strings.Repeat(" ", spaces)
			lines := strings.Split(s, "\n")
			for i, l := range lines {
				if l != "" {
					lines[i] = pad + l
				}
			}
			return strings.Join(lines, "\n")
		},
	}
}

func orEmpty(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

func isEmpty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case bool:
		return !t
	case int:
		return t == 0
	case []string:
		return len(t) == 0
	case map[string]string:
		return len(t) == 0
	default:
		return false
	}
}
