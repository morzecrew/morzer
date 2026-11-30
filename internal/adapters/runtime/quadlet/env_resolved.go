package quadlet

import (
	"bufio"
	"crypto/sha256"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/ports"
)

// environmentOf is what each container unit's container gets, read from the
// command the generator's dry run printed for it, as names and digests
// (RFC 0067 decision 1). Podman reads its `--env-file`s in order, a later one
// winning, and applies every `--env` over them in either order; a name with
// no value of its own, in either, is Podman's own environment. Measured on
// Podman 6.1.1.
func environmentOf(stdout string, units []unitFile) map[string][]ports.ResolvedVariable {
	out := map[string][]ports.ResolvedVariable{}
	for _, u := range units {
		if u.kind != kindContainer {
			continue
		}
		args := podmanOptions(execStart(stdout, u.unitName()), u)
		if args == nil {
			continue
		}
		values := map[string]*string{}
		var flags []string
		for i := 0; i < len(args); i++ {
			next := func() (string, bool) {
				if i+1 >= len(args) {
					return "", false
				}
				i++
				return args[i], true
			}
			word := args[i]
			switch {
			case strings.HasPrefix(word, "--"):
				name, value, inline := strings.Cut(word, "=")
				if name != "--env" && name != "--env-file" {
					continue
				}
				if !inline {
					var ok bool
					if value, ok = next(); !ok {
						continue
					}
				}
				if name == "--env-file" {
					readEnvFile(value, values)
					continue
				}
				flags = append(flags, value)
			case strings.HasPrefix(word, "-") && len(word) > 1:
				// A cluster of shorthands, as Podman's flag parser reads
				// one: those that take no value run on, and the first that
				// takes one has the rest of the word, past an `=`, or the
				// next word.
				cluster := word[1:]
				for j := 0; j < len(cluster); j++ {
					if !strings.ContainsRune(shorthandsWithValue, rune(cluster[j])) {
						continue
					}
					value, ok := strings.TrimPrefix(cluster[j+1:], "="), true
					if cluster[j+1:] == "" {
						value, ok = next()
					}
					if ok && cluster[j] == 'e' {
						flags = append(flags, value)
					}
					break
				}
			}
		}
		for _, f := range flags {
			k, v, ok := strings.Cut(f, "=")
			if !ok {
				values[k] = nil
				continue
			}
			values[k] = &v
		}
		for _, name := range slices.Sorted(maps.Keys(values)) {
			v := ports.ResolvedVariable{Name: name, Bare: values[name] == nil}
			if values[name] != nil {
				v.Digest = sha256.Sum256([]byte(*values[name]))
			}
			out[u.service] = append(out[u.service], v)
		}
	}
	return out
}

// shorthandsWithValue are the shorthands of `podman run` that take a value;
// -d -i -P -q -t take none (Podman 6.1.1's `podman run --help`).
const shorthandsWithValue = "acehlmpuvw"

// podmanOptions is the words of `podman run` before the image: what Podman
// reads as its own options. The generator writes the unit's Exec= words last
// and verbatim, and the image just before them, so what comes after is the
// container's command (#471, measured on Podman 6.1.1).
func podmanOptions(words []string, u unitFile) []string {
	run := slices.Index(words, "run")
	if run < 0 {
		return nil
	}
	command := 0
	if exec := u.values("Container", "Exec"); len(exec) > 0 {
		split, ok := systemdWords(exec[len(exec)-1])
		if !ok {
			return nil
		}
		command = len(split)
	}
	image := len(words) - command - 1
	if image <= run {
		return nil
	}
	return words[run+1 : image]
}

// execStart is the words of a unit's ExecStart in the dry run's output, split
// as Quadlet splits them, or nil when the unit printed none.
func execStart(stdout, unit string) []string {
	_, section, ok := strings.Cut(stdout, "---"+unit+"---\n")
	if !ok {
		return nil
	}
	if next := strings.Index(section, "\n---"); next >= 0 {
		section = section[:next]
	}
	for _, line := range strings.Split(section, "\n") {
		if cmd, ok := strings.CutPrefix(line, "ExecStart="); ok {
			words, ok := systemdWords(cmd)
			if !ok {
				return nil
			}
			return words
		}
	}
	return nil
}

// readEnvFile lays an env file's assignments over values, as Podman reads
// one: past leading spaces and tabs, a line `NAME=value` is taken as written,
// a name alone is Podman's own environment, and a blank line or a `#` comment
// is nothing.
//
// shortcut: a file that cannot be read sets nothing here, where Podman,
// running as this same user, would fail to start the container; upgrade to a
// refusal if a release's own env files ever sit where the manager can't read.
func readEnvFile(path string, values map[string]*string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scan.Scan() {
		// Podman strips leading spaces and tabs and nothing else: a space
		// before the `=` is part of the name (measured on Podman 6.1.1).
		line := strings.TrimLeft(scan.Text(), " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			values[name] = nil
			continue
		}
		values[name] = &value
	}
}
