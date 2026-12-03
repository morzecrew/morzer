package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RFC 0066 decisions 3–5: a proxy is checked where it is recorded, so a typo
// fails at `backup target add` rather than at the nightly backup.
func TestAProxyIsCheckedWhereItIsRecorded(t *testing.T) {
	for _, ok := range []string{"socks5h://127.0.0.1:1080", "socks5://[::1]:1080", "http://proxy.lan:8080", "https://proxy.lan:8443"} {
		t.Run(ok, func(t *testing.T) {
			_, err := ParseProxy(ok)
			assert.NoError(t, err)
		})
	}
	for raw, want := range map[string]string{
		"https://proxy.lan":             "not a proxy URL",
		"https://u:pw@proxy.lan:8443":   "login",
		"https://proxy.lan:8443/p":      "path",
		"socks4://127.0.0.1:1080":       "scheme",
		"socks5h://127.0.0.1":           "not a proxy URL",
		"socks5h://127.0.0.1:70000":     "not a proxy URL",
		"socks5h://127.0.0.1:0":         "not a proxy URL",
		"socks5h://user:pw@127.0.0.1:1": "login",
		"http://127.0.0.1:8080/path":    "path",
		"not a url":                     "not a proxy URL",
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := ParseProxy(raw)
			require.Error(t, err)
			assert.Contains(t, AsError(err).Message, want)
		})
	}

	base := Installation{SchemaVersion: InstallationSchemaVersion, ID: "inst_01", Product: "demo"}
	for name, c := range map[string]struct {
		target BackupTargetConfig
		sync   SyncConfig
		want   string
	}{
		"a file target":       {target: BackupTargetConfig{URL: "file:///srv/b", Proxies: []string{"socks5h://127.0.0.1:1080"}}, want: "only for s3://"},
		"an ssh target":       {target: BackupTargetConfig{URL: "ssh://u@h/b", Proxies: []string{"socks5h://127.0.0.1:1080"}}, want: "only for s3://"},
		"a bad proxy":         {target: BackupTargetConfig{URL: "s3://b/p", Proxies: []string{"ftp://x:1"}}, want: "proxies[0]"},
		"too many logins":     {target: BackupTargetConfig{URL: "s3://b/p", Proxies: []string{"socks5h://a:1"}, ProxyCredentials: []string{"x", "y"}}, want: "2 logins for 1 proxies"},
		"logins, no proxy":    {target: BackupTargetConfig{URL: "s3://b/p", ProxyCredentials: []string{"x"}}, want: "for no proxy"},
		"a bad secret":        {target: BackupTargetConfig{URL: "s3://b/p", Proxies: []string{"socks5h://a:1"}, ProxyCredentials: []string{"Not A Name"}}, want: "not a secret name"},
		"sync's proxy":        {sync: SyncConfig{Target: "file:///srv/s", Proxy: []string{"socks5h://a:1"}}, want: "sync.proxy: are only for s3:// and git+https:// targets"},
		"sync's bad proxy":    {sync: SyncConfig{Target: "s3://b/s", Proxy: []string{"ftp://x:1"}}, want: "sync.proxy[0]:"},
		"sync's logins alone": {sync: SyncConfig{ProxyCredentials: []string{"x"}}, want: "sync.proxy_credentials"},
	} {
		t.Run(name, func(t *testing.T) {
			inst := base
			if c.target.URL != "" {
				inst.Backup.Targets = []BackupTargetConfig{c.target}
			}
			inst.Sync = c.sync
			err := inst.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}

	ok := base
	ok.Backup.Targets = []BackupTargetConfig{{
		URL: "s3://b/p", Proxies: []string{"socks5h://127.0.0.1:1080", "http://127.0.0.1:8080"},
		ProxyCredentials: []string{"", "proxy_login"},
	}}
	ok.Sync = SyncConfig{Target: "s3://b/p", Proxy: []string{"socks5h://127.0.0.1:1080"}}
	assert.NoError(t, ok.Validate())

	ok.Sync = SyncConfig{}
	assert.NoError(t, ok.Validate(), "an installation that does not sync")
}

// Decision 4: a login in a proxy URL is refused so it is never written out, so
// no refusal of one prints it, however malformed the rest is.
func TestARefusedProxyURLNeverPrintsItsLogin(t *testing.T) {
	for name, raw := range map[string]string{
		"no port":             "socks5h://relay:s3cr3t@127.0.0.1",
		"no host":             "socks5h://relay:s3cr3t@:1080",
		"opaque":              "socks5h:relay:s3cr3t@127.0.0.1:1080",
		"does not parse":      "socks5h://re lay:s3cr3t@127.0.0.1:1080",
		"a bad scheme":        "ftp://relay:s3cr3t@127.0.0.1:1080",
		"a path too":          "socks5h://relay:s3cr3t@127.0.0.1:1080/p",
		"otherwise valid":     "socks5h://relay:s3cr3t@127.0.0.1:1080",
		"a :// in the login":  "socks5h:relay:s3cr3t://@127.0.0.1:1080",
		"a scheme of its own": "relay:s3cr3t://@127.0.0.1:1080",
		"over TLS":            "https://relay:s3cr3t@proxy.lan:8443",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseProxy(raw)
			require.Error(t, err)
			e := AsError(err)
			assert.NotContains(t, e.Message+" "+e.Hint, "s3cr3t")
		})
	}
}
