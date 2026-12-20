package launchctl_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/launchctl"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/fakes"
)

var ctx = context.Background()

func argv(r *fakes.Scripted) []string {
	var out []string
	for _, c := range r.Calls() {
		out = append(out, strings.Join(c.Argv, " "))
	}
	return out
}

func TestEachCallNamesTheSystemDomain(t *testing.T) {
	r := fakes.NewScripted()
	c := launchctl.New(r, launchctl.Path)
	require.NoError(t, c.Bootstrap(ctx, "/Library/LaunchDaemons/a.plist"))
	require.NoError(t, c.Bootout(ctx, "a"))
	require.NoError(t, c.Enable(ctx, "a"))
	require.NoError(t, c.Disable(ctx, "a"))
	require.NoError(t, c.Kickstart(ctx, "a", false))
	require.NoError(t, c.Kickstart(ctx, "a", true))
	assert.Equal(t, []string{
		"/bin/launchctl bootstrap system /Library/LaunchDaemons/a.plist",
		"/bin/launchctl bootout system/a",
		"/bin/launchctl enable system/a",
		"/bin/launchctl disable system/a",
		"/bin/launchctl kickstart system/a",
		"/bin/launchctl kickstart -k system/a",
	}, argv(r))
}

// launchd answers some states with a code alone: a label still booting out
// refuses a bootstrap with 5 (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the third spike).
func TestAFailureKeepsItsExitCode(t *testing.T) {
	r := fakes.NewScripted().OnExit("bootstrap", 5, "Bootstrap failed: 5: Input/output error\nmore")
	err := launchctl.New(r, launchctl.Path).Bootstrap(ctx, "/x.plist")
	require.Error(t, err)
	assert.Equal(t, 5, launchctl.ExitCode(err))
	assert.Equal(t, "launchctl bootstrap system /x.plist failed: Bootstrap failed: 5: Input/output error",
		domain.AsError(err).Message, "the first line launchctl wrote")

	r = fakes.NewScripted().OnError("bootout", errors.New("no such file"))
	err = launchctl.New(r, launchctl.Path).Bootout(ctx, "a")
	require.Error(t, err)
	assert.Equal(t, -1, launchctl.ExitCode(err))
	assert.Contains(t, err.Error(), "cannot run launchctl bootout system/a")
}

func TestPrintReadsTheJobsOwnProperties(t *testing.T) {
	r := fakes.NewScripted().OnOutput("print system/a", "system/a = {\n"+
		"\tactive count = 1\n"+
		"\tstate = running\n"+
		"\tenvironment = {\n"+
		"\t\tstate = nested\n"+
		"\t}\n"+
		"\tpid = 42\n"+
		"\tstate = later\n"+
		"}\n")
	props, ok, err := launchctl.New(r, launchctl.Path).Print(ctx, "a")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "running", props["state"], "the first, and not a nested one")
	assert.Equal(t, "42", props["pid"])

	r = fakes.NewScripted().OnExit("print system/b", 113, `Could not find service "b" in domain for system`)
	_, ok, err = launchctl.New(r, launchctl.Path).Print(ctx, "b")
	require.NoError(t, err, "a job launchd does not have is an answer")
	assert.False(t, ok)

	r = fakes.NewScripted().OnError("print", errors.New("no launchctl"))
	_, _, err = launchctl.New(r, launchctl.Path).Print(ctx, "c")
	require.Error(t, err)
}

func TestDisabledReadsBothSpellings(t *testing.T) {
	r := fakes.NewScripted().OnOutput("print-disabled system", "disabled services = {\n"+
		"\t\"dev.morzer.a\" => disabled\n"+
		"\t\"dev.morzer.b\" => enabled\n"+
		"\t\"dev.morzer.c\" => true\n"+
		"\t\"dev.morzer.d\" => false\n"+
		"}\n")
	off, err := launchctl.New(r, launchctl.Path).Disabled(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{
		"dev.morzer.a": true, "dev.morzer.b": false, "dev.morzer.c": true, "dev.morzer.d": false,
	}, off)

	r = fakes.NewScripted().OnExit("print-disabled", 1, "denied")
	_, err = launchctl.New(r, launchctl.Path).Disabled(ctx)
	require.Error(t, err)
}

func TestLabelsReadsListsLastColumn(t *testing.T) {
	r := fakes.NewScripted().OnOutput("list", "PID\tStatus\tLabel\n"+
		"-\t0\tcom.apple.SafariHistoryServiceAgent\n"+
		"412\t0\tdev.morzer.acme.app\n"+
		"-\t-9\tdev.morzer.acme.worker\n")
	labels, err := launchctl.New(r, launchctl.Path).Labels(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"com.apple.SafariHistoryServiceAgent", "dev.morzer.acme.app", "dev.morzer.acme.worker"}, labels)

	r = fakes.NewScripted().OnExit("list", 1, "denied")
	_, err = launchctl.New(r, launchctl.Path).Labels(ctx)
	require.Error(t, err)
}
