package domain

import (
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
)

// BackupTargetURL is a parsed backup target address.
//
// The grammar lives in domain rather than beside the port because it is a rule
// about what may be written into an installation, and Validate has to enforce it
// where the value is recorded. A target URL that only fails at push time is a
// target that fails during the nightly backup, three weeks after the typo.
type BackupTargetURL struct {
	// Scheme selects the adapter: file, ssh, s3.
	Scheme string

	// Host is the remote host. Empty for file:// and for s3://, whose host
	// component is the bucket and is folded into Path.
	Host string

	// Path is the directory or key prefix backups live under. For s3:// the
	// first segment is the bucket.
	Path string

	// User is the login name, for the transports that have one.
	User string

	// Raw is the URL as the operator wrote it.
	Raw string
}

// Canonical is the target's identity, independent of how it was spelled.
//
// There is deliberately no String method here. The one on ports.TargetRef
// returns what the operator wrote, which is right for a message and wrong for a
// comparison -- and a type carrying both is a type where the wrong one gets
// picked. This layer only ever needs the identity.
//
// `file:///mnt/a`, `file://localhost/mnt/a` and `file:///mnt/a/` are one
// target. Comparing the raw strings instead let all three into an installation,
// which meant the same directory was pushed to three times and pruned three
// times -- each pass seeing a state the other two had just changed.
func (u BackupTargetURL) Canonical() string {
	out := u.Scheme + "://"
	if u.User != "" {
		out += u.User + "@"
	}
	return out + u.Host + u.Path
}

// GitSchemes reach a git repository, which carries sync documents and fleet
// rows and never backups (RFC 0069 decision 1).
var GitSchemes = []string{"git+https", "git+ssh"}

// IsGitScheme reports whether scheme reaches a git repository.
func IsGitScheme(scheme string) bool { return slices.Contains(GitSchemes, scheme) }

// ParseBackupTarget parses a backup target URL.
//
// Scheme support is deliberately not checked here. Which transports a build has
// is the registry's business, and its refusal can name them ("this build
// supports: file, s3, ssh"), which a fixed list in the domain layer could not.
// What is checked is everything that would be wrong in any build.
func ParseBackupTarget(raw string) (BackupTargetURL, error) { return parseTarget(raw, false) }

// ParseSyncTarget parses what sync, the fleet and the authority's commands
// reach: every backup target, and a git repository (RFC 0069 decision 1).
func ParseSyncTarget(raw string) (BackupTargetURL, error) { return parseTarget(raw, true) }

func parseTarget(raw string, sync bool) (BackupTargetURL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return BackupTargetURL{}, Usage("the backup target URL is empty").
			WithHint("targets look like file:///mnt/usb/backups, " +
				"ssh://user@host/srv/backups, or s3://bucket/prefix")
	}
	if !strings.Contains(raw, "://") {
		return BackupTargetURL{}, Usage("%q is not a backup target URL", raw).
			WithHint("a target needs a scheme: file://, ssh:// or s3://")
	}

	u, err := url.Parse(raw)
	if err != nil {
		// With a hint like every other refusal here. A parser error alone
		// tells an operator their string is wrong without telling them
		// what a right one looks like, which is the one thing they need.
		return BackupTargetURL{}, Usage("invalid backup target %q", raw).
			WithHint("targets look like file:///mnt/usb/backups, " +
				"ssh://user@host/srv/backups, or s3://bucket/prefix")
	}

	// A credential in the URL is refused rather than accepted. This string
	// is written to installation.yaml, printed by `morzer doctor` and echoed
	// in every error message about the target, so a password in it is a
	// password in the journal and in the next support ticket.
	if u.User != nil {
		if _, hasPassword := u.User.Password(); hasPassword {
			return BackupTargetURL{}, Usage(
				"the backup target URL carries a password").
				WithHint("the URL is stored in installation.yaml and printed by " +
					"`morzer doctor`; put the credential in a secret and name it " +
					"with --credentials instead")
		}
	}

	out := BackupTargetURL{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   path.Clean("/" + u.Path),
		Raw:    raw,
	}
	if u.User != nil {
		out.User = u.User.Username()
	}

	switch u.Scheme {
	case "":
		return BackupTargetURL{}, Usage("%q is not a backup target URL", raw).
			WithHint("a target needs a scheme: file://, ssh:// or s3://")

	case "file":
		// file://host/path is a legal URL and means something under SMB.
		// Here it would silently write to a different place than the
		// operator read in their own configuration.
		if u.Host != "" && u.Host != "localhost" {
			return BackupTargetURL{}, Usage(
				"file:// backup targets are local paths, but %q names the host %q",
				raw, u.Host).
				WithHint("write file:///absolute/path -- three slashes")
		}
		out.Host = ""
		if out.Path == "/" {
			return BackupTargetURL{}, Usage("the file:// backup target has no path").
				WithHint("write file:///mnt/usb/backups")
		}

	case "ssh":
		if u.Host == "" {
			return BackupTargetURL{}, Usage("the ssh:// backup target names no host").
				WithHint("write ssh://user@host/srv/backups")
		}
		if out.Path == "/" {
			return BackupTargetURL{}, Usage("the ssh:// backup target has no path").
				WithHint("write ssh://user@host/srv/backups")
		}

	case "s3":
		// s3://bucket/prefix, because that is how every other tool spells
		// it. The bucket arrives as the URL's host and is folded into the
		// path so one Bucket() answers for it everywhere.
		if u.Host == "" {
			return BackupTargetURL{}, Usage("the s3:// backup target names no bucket").
				WithHint("write s3://bucket/prefix")
		}
		out.Path = strings.TrimSuffix("/"+u.Host+out.Path, "/")
		out.Host = ""

	case "git+https", "git+ssh":
		if !sync {
			// The scheme alone: the URL may carry a token as its login.
			return BackupTargetURL{}, Usage(
				"a %s:// URL is a git repository, which carries sync documents and fleet rows, never backups", u.Scheme).
				WithHint("name it as sync.target; back up to a file://, ssh:// or s3:// target")
		}
		// A token written as the login, as some hosts accept one, would be
		// stored and printed with the URL: an HTTPS login comes only from
		// the credential document. git+ssh:// keeps its git@ login.
		if u.Scheme == "git+https" && u.User != nil {
			return BackupTargetURL{}, Usage("the git+https:// target carries a login, which is never read from the URL").
				WithHint("put username and token in the credential document, named with sync.credentials or given with --credentials-file")
		}
		if u.Host == "" || u.Hostname() == "" {
			return BackupTargetURL{}, Usage("the %s:// target names no host", u.Scheme).
				WithHint("write git+https://github.com/owner/repo.git or git+ssh://git@github.com/owner/repo.git")
		}
		if out.Path == "/" {
			return BackupTargetURL{}, Usage("the %s:// target names no repository", u.Scheme).
				WithHint("write git+https://github.com/owner/repo.git or git+ssh://git@github.com/owner/repo.git")
		}
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
			return BackupTargetURL{}, Usage("the %s:// target carries a query or fragment", u.Scheme).
				WithHint("name the repository alone, as git clone would take it")
		}

	case "http", "https":
		return BackupTargetURL{}, Usage(
			"%q is a release source, not a backup target", raw).
			WithHint("backups are pushed, and there is no standard way to push over " +
				"https; use s3:// for an object store")
	}

	return out, nil
}

// BackupsPrefix is where every installation's backups are, under a target's
// root (RFC 0062 decision 1). Backups an older manager wrote are at the root
// itself, one directory per id.
const BackupsPrefix = "backups"

// BackupPrefix is where one installation's backups are, under a target's root:
// `backups/<product>/<installation-id>`, the shape `state/` and `fleet/` have.
//
// Refused rather than built when either part is not one path segment. Ids are
// ULIDs, but an imported installation keeps the id its export carried, and a
// prefix built from `..` or a slash would address another installation's
// backups, or leave the target.
func BackupPrefix(product, installationID string) (string, error) {
	return installationPrefix(BackupsPrefix, product, installationID)
}

// installationPrefix is `<kind>/<product>/<installation-id>`, refused when
// either part is not one path segment. The id by the allowlist the fleet row
// uses (#596): a denylist let a NUL or a newline through into a key.
func installationPrefix(kind, product, installationID string) (string, error) {
	if !isPathSegment(product) || ValidateInstallationID(installationID) != nil {
		return "", ValidationError(nil,
			"cannot place %s for installation %q of %q on a target: "+
				"each must be one path segment", kind, installationID, product)
	}
	return kind + "/" + product + "/" + installationID, nil
}

func isPathSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\`)
}

// ProxySchemes are the proxies a target can be reached through (RFC 0066
// decision 3): CONNECT over HTTP, CONNECT inside TLS to the proxy, so its
// login is never sent in the clear (RFC 0072), and SOCKS5, whose names are
// resolved by the proxy either way.
var ProxySchemes = []string{"http", "https", "socks5", "socks5h"}

// ParseProxy reads a proxy URL: a scheme ProxySchemes names and a host with
// its port, and nothing else. A login is refused because the URL is stored
// in the installation's plain state; it comes from a secret instead.
func ParseProxy(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	switch {
	case err != nil || u.Host == "" || u.Hostname() == "" || u.Port() == "" || !validPort(u.Port()):
		return nil, Usage("%q is not a proxy URL", proxyShown(raw)).
			WithHint("write socks5h://127.0.0.1:1080, http://127.0.0.1:8080 or https://proxy.example.org:443")
	case !slices.Contains(ProxySchemes, u.Scheme):
		return nil, Usage("a proxy's scheme must be one of %s, and %q is not",
			strings.Join(ProxySchemes, ", "), u.Scheme)
	case u.User != nil:
		return nil, Usage("the proxy %s carries a login, which would be stored in plain text", proxyShown(raw)).
			WithHint("put user:password in a secret and name it with --proxy-credentials")
	case strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "":
		return nil, Usage("the proxy %q has a path, query or fragment", proxyShown(raw))
	}
	return u, nil
}

// proxyShown is a proxy URL as a refusal prints it. Whatever comes before an
// `@` may be a login, parsed or not, so it is never shown, and a scheme is
// kept only when it is one a proxy may have: a malformed login can hold `://`.
func proxyShown(raw string) string {
	at := strings.LastIndex(raw, "@")
	if at < 0 {
		return raw
	}
	if scheme, _, found := strings.Cut(raw, "://"); found && slices.Contains(ProxySchemes, scheme) {
		return scheme + "://xxxxx@" + raw[at+1:]
	}
	return "xxxxx@" + raw[at+1:]
}

// checkProxies validates a target's proxies where they are recorded, naming
// them by key: a backup target's `proxies`, and sync's `proxy` setting.
func checkProxies(v *validationErrors, field, key, scheme string, proxies, creds []string) {
	if len(proxies) == 0 {
		if len(creds) > 0 {
			v.add(field+".proxy_credentials", "names logins for no proxy")
		}
		return
	}
	if scheme != "s3" && scheme != "git+https" {
		// ssh:// and git+ssh:// need a SOCKS dialer of their own, and
		// file:// is local (RFC 0066 decision 5, RFC 0069 decision 12).
		v.add(field+"."+key, "are only for s3:// and git+https:// targets")
	}
	for n, p := range proxies {
		if _, err := ParseProxy(p); err != nil {
			v.add(fmt.Sprintf("%s.%s[%d]", field, key, n), "%s", AsError(err).Message)
		}
	}
	if len(creds) > len(proxies) {
		v.add(field+".proxy_credentials", "names %d logins for %d proxies", len(creds), len(proxies))
	}
	for n, c := range creds {
		if c != "" && !ValidSecretName(c) {
			v.add(fmt.Sprintf("%s.proxy_credentials[%d]", field, n), "%q is not a secret name", c)
		}
	}
}

// AttestationsPrefix is where every installation's statements are, under a
// target's root. A manager before RFC 0082 pushed each directly below it, as
// `attestations/<operation-id>.json`, whichever installation it was.
const AttestationsPrefix = "attestations"

// AttestationPrefix is where one installation's statements are, under a
// target's root: `attestations/<product>/<installation-id>`, the shape
// BackupPrefix gives backups, and refused as it refuses (RFC 0082 decision 1).
// A statement placed with `..` in the id would land under a neighbour's
// prefix, or the shared one.
func AttestationPrefix(product, installationID string) (string, error) {
	return installationPrefix(AttestationsPrefix, product, installationID)
}
