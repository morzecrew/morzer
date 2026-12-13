package ports_test

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// s1Values are the 22 awkward values spike S1 round-tripped through systemd's
// environment-file parser on systemd 259 and 262 (spikes/0075-boot-steps-s1/
// guest/envfile.py, VALUES): newlines anywhere, the four characters systemd
// unescapes inside double quotes, what would read as a comment or a second
// assignment, and control characters.
var s1Values = []string{
	"line1\nline2",
	"trailing newline\n",
	"\nleading newline",
	"\n\n",
	"",
	"  leading and trailing spaces  ",
	"\ttab\t",
	"carriage\rreturn",
	`double "quote"`,
	"single 'quote'",
	`back\slash`,
	`ends with a backslash\`,
	"backslash before a newline\\\nnext",
	"dollar $HOME ${HOME}",
	"back`tick`",
	"# not a comment",
	"; not a comment",
	"key=value",
	"unicode \u00fc \u65e5\u672c",
	`literal \n, not a newline`,
	"control \x01 \x1b[31m",
	"-----BEGIN KEY-----\nAAAA\nBBBB\n-----END KEY-----\n",
}

// A boot step's environment file is the file systemd reads, so it is pinned
// byte for byte: each value double-quoted with `\`, `"`, `$` and a backtick
// escaped, a newline carried as it stands, one line per variable in name order
// (RFC 0075 decision 8). The golden file is what the round trip on a real
// systemd reads back (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md).
func TestABootStepsEnvironmentFileCarriesS1sValuesExactly(t *testing.T) {
	vars := make(map[string]string, len(s1Values))
	for i, v := range s1Values {
		vars[fmt.Sprintf("V%02d", i)] = v
	}
	got, err := ports.BootEnvFile(vars)
	if err != nil {
		t.Fatalf("BootEnvFile: %v", err)
	}
	path := filepath.Join("testdata", "boot-s1-values.env")
	if *update {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden file; run `go test ./internal/ports -run EnvironmentFile -update`: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("the environment file changed; review the diff and re-run with -update\n got %q\nwant %q", got, want)
	}

	for _, line := range []string{
		"V08=\"double \\\"quote\\\"\"\n",
		"V10=\"back\\\\slash\"\n",
		"V13=\"dollar \\$HOME \\${HOME}\"\n",
		"V14=\"back\\`tick\\`\"\n",
		"V00=\"line1\nline2\"\n",
		"V04=\"\"\n",
	} {
		if !strings.Contains(string(got), line) {
			t.Errorf("the file does not carry %q:\n%s", line, got)
		}
	}
	if !strings.HasPrefix(string(got), "V00=") || !strings.HasSuffix(string(got), "-----END KEY-----\n\"\n") {
		t.Errorf("the variables are not in name order:\n%s", got)
	}
}

// systemd refuses the whole file when one value holds a NUL, invalid UTF-8 or
// a Unicode noncharacter, and the step does not start (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md,
// D-8; .telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md, review of PR #568). So such a value is refused when
// the file would be written, naming the variable it came from: the parameter
// as the step reads it. U+FEFF inside a value is carried.
func TestABootStepsEnvironmentFileRefusesWhatSystemdRefuses(t *testing.T) {
	for name, value := range map[string]string{
		"a NUL":         "a\x00b",
		"invalid UTF-8": "\xff\xfe",
		"U+FDD0":        "a\uFDD0b",
		"U+FFFE":        "a\uFFFEb",
		"U+1FFFE":       "a\U0001FFFEb",
		"U+10FFFF":      "a\U0010FFFFb",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ports.BootEnvFile(map[string]string{"DEMO_PRODUCT": "demo", "DEMO_PARAM_MOTD": value})
			if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), "DEMO_PARAM_MOTD") {
				t.Errorf("%s was not refused naming the parameter: %v", name, err)
			}
		})
	}
	if _, err := ports.BootEnvFile(map[string]string{"V": "a\uFEFFb"}); err != nil {
		t.Errorf("U+FEFF, which systemd carries, was refused: %v", err)
	}

	// A key that is not a variable name would be dropped, or would write a
	// second assignment of the manager's choosing.
	for _, key := range []string{"", "1V", "V-W", "A=B", "A\nB", "A B"} {
		t.Run("key "+strconv.Quote(key), func(t *testing.T) {
			if _, err := ports.BootEnvFile(map[string]string{key: "x"}); !errors.Is(err, domain.ErrInternal) {
				t.Errorf("the key %q was written: %v", key, err)
			}
		})
	}

	if got, err := ports.BootEnvFile(nil); err != nil || len(got) != 0 {
		t.Errorf("no variables give %q, %v; want an empty file", got, err)
	}
}
