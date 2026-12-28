package clitest_test

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/clitest"
	"github.com/morzecrew/morzer/test/fakes"
)

// An older manager runs this and reads its answer: each installation is
// proved with its own state, one that fails does not fail the command, and
// nothing on the machine changes (spec 0089 §5.4).
func TestManagerProofAnswersForEveryInstallation(t *testing.T) {
	r := clitest.NewInstalled(t)
	r.Run("init", "--product", "wiki", "--no-recovery-recipient", "--domain", "wiki.example",
		"--install-units=false").ExitCode(0)
	r.Corrupt("var", "lib", "wiki", "manager", "installation.json")

	before := fakes.Tree(t, r.Root)
	res := r.Run("manager-proof", "--json").ExitCode(0).FieldLen("data.installations", 2)
	assert.Equal(t, before, fakes.Tree(t, r.Root), "the proof changed the machine")

	list, ok := res.Field("data.installations").([]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"product": "demo", "result": "ok"}, list[0])
	wiki, ok := list[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "wiki", wiki["product"])
	assert.Equal(t, "failed", wiki["result"])
	assert.Contains(t, wiki["message"], "is not valid JSON")

	// As the older manager reads it, over the same tree.
	t.Setenv(asMorzer, "1")
	self, err := os.Executable()
	require.NoError(t, err)
	answers, err := signed.New(infraexec.New()).Prove(context.Background(), self, r.Root)
	require.NoError(t, err)
	require.Len(t, answers, 2)
	assert.Equal(t, ports.InstallationProof{Product: "demo", Result: ports.ProofOK}, answers[0])
	assert.Equal(t, ports.ProofFailed, answers[1].Result)
	assert.Contains(t, answers[1].Message, "is not valid JSON")
}

func TestManagerProofIsNotForAnOperator(t *testing.T) {
	r := clitest.New(t)
	r.Run("--help").ExitCode(0).NoOutputContains("manager-proof")
	r.Run("manager-proof").ExitCode(2).StderrContains("only with --json")
}
