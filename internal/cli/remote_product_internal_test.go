package cli

import (
	"path/filepath"
	"testing"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// TestARemoteReaderNamesTheProductTheCommandSelected. A shell pinned to one
// product with MORZER_PRODUCT, running a command that --config points at
// another, read the target for the pinned one and missed the configured
// product's backups (RFC 0062 decision 13).
func TestARemoteReaderNamesTheProductTheCommandSelected(t *testing.T) {
	selected := func(t *testing.T, configDir, product string) string {
		t.Helper()
		app := &App{Deps: &ops.Deps{}}
		app.Flags.configDir, app.Flags.product = configDir, product
		paths, err := app.resolvePaths(t.Context())
		if err != nil {
			t.Fatalf("the selection was refused: %v", err)
		}
		app.Deps.Paths = paths
		return app.chosenProduct()
	}

	t.Setenv(ProductEnv, "demo")
	config := filepath.Join(t.TempDir(), "etc", "other", "installation.yaml")
	if got := selected(t, config, ""); got != "other" {
		t.Errorf("--config selected other and the reader was given %q", got)
	}
	if got := selected(t, "", "third"); got != "third" {
		t.Errorf("--product selected third and the reader was given %q", got)
	}
	if got := selected(t, "", ""); got != "demo" {
		t.Errorf("MORZER_PRODUCT selected demo and the reader was given %q", got)
	}

	t.Setenv(ProductEnv, "")
	if got := selected(t, "", ""); got != "" {
		t.Errorf("nobody chose a product and the reader was given %q, the placeholder", got)
	}
}
