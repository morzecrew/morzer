package clitest_test

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"testing"

	"github.com/morzecrew/morzer/internal/cli"
)

// asMorzer makes this test binary morzer itself: the console hands the
// terminal to the running executable (RFC 0073 §5.8), which under test is
// this binary, and set here it runs the command it was given as main does.
const asMorzer = "CLITEST_AS_MORZER"

func TestMain(m *testing.M) {
	if os.Getenv(asMorzer) == "1" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-ctx.Done()
			stop()
		}()
		code := cli.Execute(ctx, cli.BuildInfo{Version: "test"}, os.Args[1:])
		stop()
		os.Exit(code)
	}
	os.Exit(m.Run())
}
