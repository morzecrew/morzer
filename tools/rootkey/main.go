// Command rootkey mints the ML-DSA-87 root that morzer's own releases are
// signed with (RFC 0078 P2), and signs each release with it (P3). Run it on a
// machine with no network, keep the seed file offline, and hand over the
// public line alone: the root never enters CI (decision 14), and it is never
// built into the manager.
//
//	go run ./tools/rootkey generate -seed PATH
//
// It writes the key's 32-byte seed to PATH as one line, `mldsa87-seed:<base64>`,
// created exclusively at 0400, and prints the public key line, which goes in
// morzer.mldsa87.pub, and the key's fingerprint. No public key starts with
// the seed's prefix, so a seed pasted where a public key goes is refused
// rather than read as one.
//
//	go run ./tools/rootkey sign -seed PATH -in SHA256SUMS -out SHA256SUMS.sigs
//
// It signs a release's SHA256SUMS with the root for the `manager` purpose and
// writes the set a self-update reads, SHA256SUMS.sigs, which must not exist.
// It writes it only once the set verifies against morzer.mldsa87.pub, the
// root compiled into the tool from this tree, through the check a
// self-update runs: a set that does not verify would make every manager from
// 0.24.0 refuse the release.
package main

import (
	"context"
	"crypto/mldsa"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// seedPrefix starts a seed file's one line.
const seedPrefix = "mldsa87-seed:"

const usage = "usage: rootkey generate -seed PATH | rootkey sign -seed PATH -in SHA256SUMS -out SHA256SUMS.sigs"

func main() {
	if err := run(os.Args[1:], os.Stdout, signed.RootKey()); err != nil {
		fmt.Fprintln(os.Stderr, "rootkey:", err)
		os.Exit(1)
	}
}

// run runs the command args name. sign checks what it signed against root,
// which is the compiled-in root in every run but a test's.
func run(args []string, out io.Writer, root domain.PublicKey) error {
	if len(args) > 0 && args[0] == "sign" {
		return sign(args[1:], out, root)
	}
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

// sign writes the root's signature set over -in to -out.
func sign(args []string, out io.Writer, root domain.PublicKey) error {
	flags := flag.NewFlagSet("sign", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	seedPath := flags.String("seed", "", "the root's seed file")
	inPath := flags.String("in", "", "the release's SHA256SUMS")
	outPath := flags.String("out", "", "where to write SHA256SUMS.sigs; it must not exist")
	if err := flags.Parse(args); err != nil || *seedPath == "" || *inPath == "" || *outPath == "" || flags.NArg() > 0 {
		return errors.New(usage)
	}

	sums, err := os.ReadFile(*inPath) //nolint:gosec // the file the maintainer names
	if err != nil {
		return err
	}
	entries, err := signmldsa.New(*seedPath, domain.SuiteMLDSA87).
		SignSet(context.Background(), sums, domain.PurposeManager)
	if err != nil {
		return err
	}
	raw, err := domain.FormatSignatureFile(ports.ManagerSignaturesFileName, domain.PurposeManager, entries)
	if err != nil {
		return err
	}
	// One mldsa87 entry against an mldsa87 root: the check passes only when
	// it verifies, so a seed that is not the root's is refused here.
	if err := signed.CheckSignatureSet(sums, raw, root); err != nil {
		return fmt.Errorf("the set does not verify against %s, so nothing was written: %w",
			root.Fingerprint(), err)
	}
	created, err := atomicfs.CreateExclusive(*outPath, raw, 0o644)
	switch {
	case err != nil:
		return err
	case !created:
		return fmt.Errorf("%s exists, and is never overwritten", *outPath)
	}
	_, err = fmt.Fprintf(out, "%s verifies against %s\n", *outPath, root.Fingerprint())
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
