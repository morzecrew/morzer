package clitest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// T16 through the command as main wires it. A row published to the selected
// installation's own target is read only when asked for, and verified against
// the roster `--expect` names. The roster also names an installation that
// never published, and a row on the target will not parse: neither is drawn
// healthy, and the console changes nothing it reads. The console is opened on
// the other installation, which has no target: the read is the selected
// one's, through its own scope (§10).
func TestTheFleetPanelVerifiesWhatItReadsOnlyWhenAsked(t *testing.T) {
	r := withTwoInstallations(t)
	target := "file://" + r.Path("fleet-target")
	r.Run("--product", "demo", "backup", "target", "add", target).ExitCode(0)
	r.Run("--product", "demo", "fleet", "publish", "--target", target).ExitCode(0)
	row := r.Run("--json", "--product", "demo", "fleet", "publish", "--dry-run", "--target", target).ExitCode(0)
	id := fmt.Sprint(row.Field("data.row.installation_id"))
	key := fmt.Sprint(row.Field("data.row.signing_key"))

	const absent, broken = "inst_01K2Z9QW8ERT6YH3VXNBM5CDFG", "inst_01K2Z9QW8ERT6YH3VXNBM5CDFH"
	roster := r.Path("roster.yaml")
	require.NoError(t, os.WriteFile(roster, fmt.Appendf(nil,
		"schema: 1\ninstallations:\n  - product: demo\n    id: %s\n    key: %q\n  - product: edge\n    id: %s\n    key: %q\n",
		id, key, absent, key), 0o600))
	corrupt := filepath.Join(r.Path("fleet-target"), "fleet", "wiki", broken, "status.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(corrupt), 0o755))
	require.NoError(t, os.WriteFile(corrupt, []byte("{not a row"), 0o600))
	before := treeOf(t, r.Root)

	// Wide enough for every column of the table, the verdict's included.
	console := openConsoleSized(t, nil, 220, r.Root, "--product", "sandbox", "--expect="+roster)
	// The scope drawn first: a key before it has nothing to move.
	console.waitFor(t, "Fleet", "demo")
	console.press(t, ":demo")
	console.press(t, "\r")
	// The scope's title, not its id: the two ids were made a second apart,
	// so they begin alike, and the renderer writes only the cells that
	// change.
	console.waitForNew(t, "demo  embedded")
	console.press(t, "6")
	console.waitForNew(t, "not read: r reads the fleet's rows off this installation's targets")
	console.press(t, "r")
	console.waitForNew(t, "verified")
	// Each row's problem in full, in the preview of the row under the
	// cursor.
	console.press(t, "j")
	console.press(t, "j")
	console.waitFor(t, "the roster expects this installation; no target holds a row",
		"it is not a fleet row")
	// Bubble Tea v2 moves the cursor over a blank run instead of writing
	// spaces, so a move reads as the gap it leaves.
	shown := ansi.Strip(cursorMove.ReplaceAllString(console.output(), " "))
	assert.Regexp(t, `demo +1\.2\.0 .*verified`, shown, "the published row is verified against the roster")
	for _, id := range []string{absent, broken} {
		assert.Regexp(t, id+` +— +— +— `, shown, "a row with no verified report shows no health")
	}
	console.quit(t)
	assert.Equal(t, before, treeOf(t, r.Root), "reading the fleet changed an installation's files")
}

// cursorMove is a cursor movement: forward, to a column, or to a position.
var cursorMove = regexp.MustCompile(`\x1b\[[0-9;]*[CGH]`)
