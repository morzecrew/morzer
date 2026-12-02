package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

func loginFileHolding(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "login")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestALoginFileIsOneLineOrEmpty(t *testing.T) {
	for name, tc := range map[string]struct {
		content string
		want    ops.ProxyLogin
	}{
		"empty":                     {"", ops.ProxyLogin{}},
		"only whitespace":           {" \n\t\n\r\n", ops.ProxyLogin{}},
		"one line":                  {"relay:pw", ops.ProxyLogin{Username: "relay", Password: "pw"}},
		"with its line end":         {"relay:pw\r\n", ops.ProxyLogin{Username: "relay", Password: "pw"}},
		"with blank lines after it": {"relay:pw\n\n \n", ops.ProxyLogin{Username: "relay", Password: "pw"}},
		"a colon in the password":   {"relay:p:w\n", ops.ProxyLogin{Username: "relay", Password: "p:w"}},
		"at the size limit": {"relay:" + strings.Repeat("p", maxProxyLoginFile-len("relay:")),
			ops.ProxyLogin{Username: "relay", Password: strings.Repeat("p", maxProxyLoginFile-len("relay:"))}},
	} {
		t.Run(name, func(t *testing.T) {
			logins, err := readProxyLogins([]string{loginFileHolding(t, tc.content)})
			require.NoError(t, err)
			assert.Equal(t, []ops.ProxyLogin{tc.want}, logins)
		})
	}
}

// A file that holds more than a login is refused rather than read in part: a
// blank first line would otherwise ask the proxy with no login at all.
func TestALoginFileThatHoldsMoreIsRefused(t *testing.T) {
	for name, content := range map[string]string{
		"a blank line before the login":  "\nrelay:pw1a2b\n",
		"whitespace before the login":    " \t\r\nrelay:pw1a2b",
		"a second line after the login":  "relay:pw1a2b\nother:pw1a2b\n",
		"no colon":                       "relaypw1a2b\n",
		"no user":                        ":pw1a2b\n",
		"larger than any login could be": "relay:" + strings.Repeat("pw1a2b", maxProxyLoginFile/6),
	} {
		t.Run(name, func(t *testing.T) {
			empty := loginFileHolding(t, "")
			_, err := readProxyLogins([]string{empty, loginFileHolding(t, content)})
			require.ErrorIs(t, err, domain.ErrUsage)
			assert.Contains(t, err.Error(), "for --proxy 2")
			assert.NotContains(t, err.Error(), "pw1a2b")
			assert.NotContains(t, err.Error(), "relay")
		})
	}
}
