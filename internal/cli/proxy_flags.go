package cli

import (
	"os"
	"strings"

	"github.com/spf13/pflag"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// proxyFlags are --proxy and --proxy-credentials-file, for a command that
// reaches a target it names on a machine that may hold no secret state, an
// authority's (#492, RFC 0066), and --proxy-credentials beside them for one
// that runs on a machine with an installation.
type proxyFlags struct {
	proxies      []string
	secretLogins []string
	loginFiles   []string
}

// bind registers --proxy and --proxy-credentials-file.
func (p *proxyFlags) bind(f *pflag.FlagSet, what string) {
	f.StringArrayVar(&p.proxies, "proxy", nil,
		what+" through this proxy (socks5h://, socks5:// or http://); repeat for "+
			"fallbacks, tried in order, never connecting directly")
	bindProxyLoginFiles(f, &p.loginFiles)
}

// bindWithSecrets registers --proxy-credentials too, logins named as secrets.
func (p *proxyFlags) bindWithSecrets(f *pflag.FlagSet, what string) {
	bindProxies(f, &p.proxies, &p.secretLogins, what)
	bindProxyLoginFiles(f, &p.loginFiles)
}

// options is opts with the proxies and their logins, which need a target.
func (p proxyFlags) options(opts ops.TargetOptions) (ops.TargetOptions, error) {
	if len(p.proxies) == 0 && len(p.secretLogins) == 0 && len(p.loginFiles) == 0 {
		return opts, nil
	}
	if opts.URL == "" {
		return opts, domain.Usage("--proxy needs a target to reach").
			WithHint("name the target with --target, or as the argument where the command takes one")
	}
	logins, err := readProxyLogins(p.loginFiles)
	if err != nil {
		return opts, err
	}
	opts.Proxies, opts.ProxyCredentials, opts.ProxyLogins = p.proxies, p.secretLogins, logins
	return opts, nil
}

// bindProxyLoginFiles registers --proxy-credentials-file.
func bindProxyLoginFiles(f *pflag.FlagSet, files *[]string) {
	f.StringArrayVar(files, "proxy-credentials-file", nil,
		"file holding user:password for the --proxy at the same position, read as "+
			"--credentials-file is; repeat once per --proxy, an empty file for none")
}

// readProxyLogins reads one login per file: its first line, user:password,
// split at the first colon, or none for an empty file. Read like a credentials
// file, so a /proc/self/fd/N path keeps the password out of argv; a file that
// is not a login is named with its position, never with what it holds.
func readProxyLogins(paths []string) ([]ops.ProxyLogin, error) {
	logins := make([]ops.ProxyLogin, len(paths))
	for n, path := range paths {
		data, err := os.ReadFile(path) //nolint:gosec // a path the operator named
		if err != nil {
			return nil, domain.Usage("cannot read the proxy login file %s: %v", path, err)
		}
		line, _, _ := strings.Cut(string(data), "\n")
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		user, password, ok := strings.Cut(line, ":")
		if !ok || user == "" {
			return nil, domain.Usage("the proxy login file %s, for --proxy %d, does not hold user:password", path, n+1).
				WithHint("write the login as user:password on the first line, or leave the file empty for none")
		}
		logins[n] = ops.ProxyLogin{Username: user, Password: password}
	}
	return logins, nil
}
