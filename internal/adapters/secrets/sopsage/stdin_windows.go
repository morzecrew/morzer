package sopsage

// encryptArgv is the sops command that encrypts what it reads on standard
// input, with flags. Windows has no /dev/stdin: sops reads standard input
// through its encrypt command alone, from sops 3.10, which takes a name it
// reads nothing from. --input-type still says the format.
func encryptArgv(sops string, flags ...string) []string {
	return append(append([]string{sops, "encrypt"}, flags...), "--filename-override", "state.json")
}
