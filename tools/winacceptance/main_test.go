//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A purge may leave its own journal and attestation, and the empty locks it
// held, and nothing else: no other file, no other folder, empty or not.
func TestWindowsPurgeKeepsOnlyItsOwnRecord(t *testing.T) {
	tree := t.TempDir()
	r := &run{tree: tree}
	state := filepath.Join(tree, "var", "lib", product)
	put := func(rel string, data string) {
		path := filepath.Join(state, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(data), 0o644))
	}
	put(`manager\operations-removed-op_1.jsonl.zst`, "journal")
	put(`attestations\op_1.json`, "{}")
	put(`attestations\op_1.json.minisig`, "sig")
	put(`manager\locks\deployment.lock`, "")
	assert.Empty(t, r.kept())

	require.NoError(t, os.Mkdir(filepath.Join(state, "data"), 0o755))
	put(`manager\locks\facts.lock`, "held")
	put(`attestations\op_2.json`, "{}")
	assert.ElementsMatch(t, []string{
		filepath.Join(state, "data"),
		filepath.Join(state, `manager\locks\facts.lock`),
		filepath.Join(state, `attestations\op_2.json`),
	}, r.kept())
}
