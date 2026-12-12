package ops

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sort"

	"github.com/morzecrew/morzer/internal/domain"
)

// `morzer attest log` — the local record, newest first.
//
// Deliberately not `verify` with less output. This reads what the statements
// *say*; verify establishes whether to believe them, which needs a key and can
// fail. An operator asking "what has this machine done" during an incident
// should not have their answer withheld because a signature is missing, and an
// operator asking "can I trust this" should not be answered by a listing.

// LogEntry is one statement as a listing shows it.
type LogEntry struct {
	Operation string      `json:"operation"`
	Kind      string      `json:"kind"`
	Outcome   string      `json:"outcome"`
	Started   domain.Time `json:"started"`

	// From and To are the versions the operation moved between. Empty for
	// an operation that moved neither -- an `apply` or a `config`.
	From string `json:"from_version,omitempty"`
	To   string `json:"to_version,omitempty"`

	// Signed is whether a detached signature sits beside the document. Not
	// whether it verifies: that is `attest verify`, and saying "signed"
	// here for a signature nobody checked would be the overclaim RFC 0025
	// §4.3 exists to refuse.
	Signed bool `json:"signed"`

	File string `json:"file"`

	// Unreadable marks a file in the directory that is not a statement,
	// reported rather than skipped: something unparseable among the audit
	// records is itself worth seeing.
	Unreadable string `json:"unreadable,omitempty"`
}

// AttestLog reads this installation's statements, newest first.
func AttestLog(ctx context.Context, d *Deps, opts VerifyOptions) ([]LogEntry, error) {
	path := opts.Path
	if path == "" {
		path = d.Paths.AttestationsDir()
	}

	// A listing checks nothing, so an empty one is an answer rather than a
	// failure: an installation that has not run an operation since upgrading
	// has recorded none, and its own directory may not exist yet. A path the
	// operator named that is not there is still refused. `attest verify`
	// refuses an empty set, because there "nothing" would read as "checked".
	files, err := statementFiles(path)
	if err != nil && (opts.Path != "" || !errors.Is(err, domain.ErrNotFound)) {
		return nil, err
	}

	out := make([]LogEntry, 0, len(files))
	for _, file := range files {
		entry := LogEntry{File: file, Signed: hasSignature(file)}

		body, err := os.ReadFile(file)
		if err != nil {
			entry.Unreadable = domain.AsError(err).Message
			out = append(out, entry)
			continue
		}

		var stmt domain.Statement
		if err := json.Unmarshal(body, &stmt); err != nil {
			entry.Unreadable = "not a JSON statement: " + err.Error()
			out = append(out, entry)
			continue
		}

		entry.Operation = stmt.Predicate.Operation.ID
		entry.Kind = stmt.Predicate.Operation.Kind
		entry.Outcome = stmt.Predicate.Operation.Outcome
		entry.Started = stmt.Predicate.Operation.Started
		entry.From = stmt.Predicate.Release.FromVersion
		entry.To = stmt.Predicate.Release.ToVersion
		out = append(out, entry)
	}

	// By the operation's own start time, not by filename. A directory an
	// auditor assembled by hand need not be this machine's directory at
	// all, so ordering by what the documents say keeps the answer about the
	// history rather than about how the files were named.
	//
	// **Ties are ordinary, and are broken by id.** `domain.Time` truncates
	// to the second, so an `apply` and the `config` that follows it in a
	// script share a timestamp — this is not an edge case, it is what a
	// deploy script produces. Left at that, a tied pair would print in
	// filename order, which is oldest first: a listing that says "newest
	// first" and is backwards inside every second.
	//
	// Descending id is the right refinement rather than merely a stable
	// one. Operation ids are ULIDs, whose first 48 bits are the mint time in
	// milliseconds, so lexicographic order *is* time order at a thousand
	// times the resolution the timestamp survives at. An id from somewhere
	// else degrades to a lexicographic comparison, which is no worse than
	// the arbitrary order it replaces.
	//
	// An unreadable file needs no case of its own: its time never parsed,
	// so it is the zero time, and newest-first puts it at the end — visible
	// rather than leading a listing nobody reads past.
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Started.Equal(out[j].Started.Time) {
			return out[i].Started.After(out[j].Started.Time)
		}
		return out[i].Operation > out[j].Operation
	})
	return out, nil
}

// hasSignature reports whether a detached signature sits beside a statement.
// Only one that is not there is none: one that cannot be looked at counts, a
// link to nothing included, so a push sends it and says why it failed, and
// `attest verify` reports it.
func hasSignature(file string) bool {
	_, err := os.Lstat(file + minisigExt)
	return !errors.Is(err, fs.ErrNotExist)
}
