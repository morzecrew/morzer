package ports

import "context"

// HintLookup is how a hint is read (#484): through Resolver, a DNS over HTTPS
// URL, over Proxies when there are any and never directly then; with no
// Resolver, through the system resolver.
type HintLookup struct {
	Resolver string
	Proxies  []ProxyRoute
}

// HintResolver reads a sync hint: the TXT strings at a DNS name (#482). It
// reads and never interprets them: all a hint says is that its set changed.
type HintResolver interface {
	LookupTXT(ctx context.Context, name string, via HintLookup) ([]string, error)
}
