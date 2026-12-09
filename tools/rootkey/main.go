// Command rootkey mints the ML-DSA-87 root that morzer's own releases are
// signed with (RFC 0078 P2). Run it on a machine with no network, keep the
// seed file offline, and hand over the public line alone: the root never
// enters CI (decision 14), and it is never built into the manager.
//
//	go run ./tools/rootkey generate -seed PATH
//
// It writes the key's 32-byte seed to PATH as one line, `mldsa87-seed:<base64>`,
// created exclusively at 0400, and prints the public key line, which goes in
// morzer.mldsa87.pub, and the key's fingerprint. No public key starts with
// the seed's prefix, so a seed pasted where a public key goes is refused
// rather than read as one.
package main

import (
	"crypto/mldsa"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/domain"
)

// seedPrefix starts a seed file's one line.
const seedPrefix = "mldsa87-seed:"

const usage = "usage: rootkey generate -seed PATH"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "rootkey:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "generate" {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet("generate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	seedPath := flags.String("seed", "", "where to write the seed; it must not exist")
	if err := flags.Parse(args[1:]); err != nil || *seedPath == "" || flags.NArg() > 0 {
		return errors.New(usage)
	}

	sk, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		return err
	}
	pub, err := domain.ParsePublicKey(string(domain.SuiteMLDSA87) + ":" +
		base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes()))
	if err != nil {
		return err
	}
	if err := writeSeed(*seedPath, sk.Bytes()); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\nfingerprint %s\n", pub, pub.Fingerprint())
	return err
}

// writeSeed creates path, which must not exist, holding seed at 0400. A
// write that fails takes the file away, so no partial seed is left to keep.
func writeSeed(path string, seed []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400) //nolint:gosec // the path the maintainer names
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	if err = f.Chmod(0o400); err != nil {
		return err
	}
	if _, err = io.WriteString(f, seedPrefix+base64.StdEncoding.EncodeToString(seed)+"\n"); err != nil {
		return err
	}
	// On disk before the key is printed, its directory entry too: a seed
	// lost to a power cut after its key was published is a root nobody
	// can sign with.
	if err = f.Sync(); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// syncDir flushes the directory holding a file just created.
func syncDir(path string) error {
	d, err := os.Open(path) //nolint:gosec // the directory the operator named
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
