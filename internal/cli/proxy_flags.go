package cli

import (
	"io"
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
		what+" through this proxy (socks5h://, socks5://, http:// or https://); repeat for "+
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

// maxProxyLoginFile bounds a login file as it is read: no login is larger.
const maxProxyLoginFile = 64 << 10

// readProxyLogins reads one login per file: user:password on one line, split
// at the first colon, or none for a file that is empty or only whitespace. Read
// like a credentials file, so a /proc/self/fd/N path keeps the password out of
// argv; a file that is not a login is named with its position, never with what
// it holds.
func readProxyLogins(paths []string) ([]ops.ProxyLogin, error) {
	logins := make([]ops.ProxyLogin, len(paths))
	for n, path := range paths {
		text, err := readProxyLoginFile(path, n+1)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		// Its line end and blank lines after it aside, the login is the whole
		// file: a blank first line would otherwise ask the proxy with none.
		line, rest, _ := strings.Cut(text, "\n")
		user, password, ok := strings.Cut(strings.TrimSuffix(line, "\r"), ":")
		if !ok || strings.TrimSpace(user) == "" || strings.TrimSpace(rest) != "" {
			return nil, domain.Usage("the proxy login file %s, for --proxy %d, does not hold user:password alone", path, n+1).
				WithHint("write the login as user:password on one line, or leave the file empty for none")
		}
		logins[n] = ops.ProxyLogin{Username: user, Password: password}
	}
	return logins, nil
}

// readProxyLoginFile reads a login file through a limit, as it is read rather
// than by its size, so a pipe is read as a file is.
func readProxyLoginFile(path string, position int) (string, error) {
	f, err := os.Open(path) //nolint:gosec // a path the operator named
	if err != nil {
		return "", domain.Usage("cannot read the proxy login file %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxProxyLoginFile+1))
	if err != nil {
		return "", domain.Usage("cannot read the proxy login file %s: %v", path, err)
	}
	if len(data) > maxProxyLoginFile {
		return "", domain.Usage("the proxy login file %s, for --proxy %d, is larger than %d KiB, which no login is",
			path, position, maxProxyLoginFile>>10)
	}
	return string(data), nil
}
