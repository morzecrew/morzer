//go:build !windows

package sopsage

// encryptArgv is the sops command that encrypts what it reads on standard
// input, with flags: through /dev/stdin, which every sops reads.
func encryptArgv(sops string, flags ...string) []string {
	return append(append([]string{sops, "--encrypt"}, flags...), "/dev/stdin")
}
