// A module of its own, so the root module's `go build ./...`, its tests and
// its lint never see these Windows-only probes.
module github.com/morzecrew/morzer/spikes/0079-windows

go 1.27

require golang.org/x/sys v0.50.0
