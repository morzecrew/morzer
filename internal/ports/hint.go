package ports

import "context"

// HintResolver reads a sync hint: the TXT strings at a DNS name (#482). It
// reads and never interprets them: all a hint says is that its set changed.
type HintResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}
