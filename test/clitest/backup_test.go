package clitest

import (
	"strings"
	"testing"
)

// What an operator sees of a compressed backup (RFC 0081 decisions 13 and 14),
// as the commands print it: the flags and renderings no suite reaches.

// TestABackupShowsWhatItHoldsBeforeCompression: the summary after `backup`,
// `backup list`'s last column, and `logical_size` under `--json`.
func TestABackupShowsWhatItHoldsBeforeCompression(t *testing.T) {
	r := NewInstalled(t)

	r.Run("backup", "--no-push").ExitCode(0).OutputContains("before compression)")

	list := r.Run("backup", "list").ExitCode(0)
	lines := strings.Split(strings.TrimSpace(list.Stdout), "\n")
	header := strings.Fields(lines[0])
	if strings.Join(header, " ") != "ID TAKEN SIZE LOGICAL" {
		t.Errorf("`backup list` moved a column or did not add `logical` last:\n%s", list.Stdout)
	}
	if row := strings.Fields(lines[1]); len(row) != 5 {
		t.Errorf("a compressed backup's row is not id, taken (two words), size and logical:\n%s", list.Stdout)
	}

	data := r.Run("--json", "backup", "list").ExitCode(0)
	stored, _ := data.Field("data.0.size").(float64)
	logical, _ := data.Field("data.0.logical_size").(float64)
	if logical <= 0 || stored <= 0 {
		t.Errorf("`backup list --json` carries size %v and logical_size %v:\n%s", stored, logical, data.Stdout)
	}
}

// TestBackupInspectShowsEachComponent, plain and as the manifest under
// `--json`, for the newest backup and for one named by id.
func TestBackupInspectShowsEachComponent(t *testing.T) {
	r := NewInstalled(t)
	r.Run("backup", "--no-push").ExitCode(0)
	id, _ := r.Run("--json", "backup", "list").Field("data.0.id").(string)
	if id == "" {
		t.Fatal("`backup list --json` names no backup")
	}

	r.Run("backup", "inspect").ExitCode(0).
		StdoutContains("backup "+id, "PATH", "STORED", "LOGICAL", "COMPRESSION", ".zst.age", "zstd")
	r.Run("backup", "inspect", id).ExitCode(0).StdoutContains("backup " + id)

	manifest := r.Run("--json", "backup", "inspect", id).ExitCode(0)
	manifest.FieldEquals("data.id", id)
	manifest.FieldEquals("data.schema_version", float64(5))
	if _, ok := manifest.Field("data.components").([]any); !ok {
		t.Errorf("`backup inspect --json` carries no components:\n%s", manifest.Stdout)
	}

	r.Run("backup", "inspect", "20000101T000000Z").Failed()
}
