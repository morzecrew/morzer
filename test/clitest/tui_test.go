package clitest_test

import (
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/clitest"
)

// `morzer tui` outside a terminal: refused before anything is drawn, with the
// commands that give the same reports as text (RFC 0073 decision 11, T08).
func TestTheConsoleRefusesARunItCannotDrawOn(t *testing.T) {
	r := clitest.NewInstalled(t)

	r.Run("tui").
		ExitCode(domain.ExitUsage).
		SaysAll("tui needs a terminal", "morzer ls", "morzer status")
	r.Run("--json", "tui").
		ExitCode(domain.ExitUsage).
		SaysAll("tui and --json cannot be combined")
	r.Run("tui", "--help").
		ExitCode(0).
		StdoutContains("Its reads change nothing")
}
