package github_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/github"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

func serve(t *testing.T, status int, body string) *github.Feed {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEmpty(t, r.Header.Get("User-Agent"), "GitHub refuses a request without a User-Agent")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return github.At(srv.URL, srv.URL, srv.Client())
}

// The newest is the highest published version, not the first listed: drafts,
// prereleases, tags with build metadata and tags that are not versions are
// skipped, and a later patch to an older line does not outrank the newer line.
func TestTheNewestIsTheHighestPublishedVersion(t *testing.T) {
	feed := serve(t, http.StatusOK, `[
		{"tag_name":"v0.11.4","html_url":"https://example.test/v0.11.4","assets":[{"name":"morzer_0.11.4_linux_amd64.tar.zst"}]},
		{"tag_name":"v0.14.0","html_url":"https://example.test/v0.14.0","draft":true,"assets":[{"name":"morzer_0.14.0_linux_amd64.tar.zst"}]},
		{"tag_name":"v0.15.0","html_url":"https://example.test/v0.15.0","prerelease":true,"assets":[{"name":"morzer_0.15.0_linux_amd64.tar.zst"}]},
		{"tag_name":"v0.13.0-rc.2","html_url":"https://example.test/v0.13.0-rc.2","assets":[{"name":"morzer_0.13.0-rc.2_linux_amd64.tar.zst"}]},
		{"tag_name":"nightly","html_url":"https://example.test/nightly","assets":[{"name":"morzer_nightly_linux_amd64.tar.zst"}]},
		{"tag_name":"v0.12.1+rebuild","html_url":"https://example.test/v0.12.1+rebuild","assets":[{"name":"morzer_0.12.1+rebuild_linux_amd64.tar.zst"}]},
		{"tag_name":"v0.12.1","html_url":"https://example.test/v0.12.1","assets":[{"name":"morzer_0.12.1_linux_amd64.tar.zst"}]},
		{"tag_name":"v0.12.0","html_url":"https://example.test/v0.12.0","assets":[{"name":"morzer_0.12.0_linux_amd64.tar.zst"}]}
	]`)

	newest, got, err := feed.Newest(context.Background(), "linux", "amd64")
	require.NoError(t, err)
	assert.Equal(t, newest, got)
	assert.Equal(t, "0.12.1", got.Version.String())
	assert.Equal(t, "https://github.com/morzecrew/morzer/releases/tag/v0.12.1", got.URL,
		"the page is built from the tag, never taken from the feed")
}

// The newest a platform can install is a release that publishes its archive:
// one built without a platform's acceptance record carries none for it, and is
// skipped for an older one that does, by the names its assets list, while it
// stays the newest release. A Windows archive is a zip, so a tar.zst under its
// name is not one.
func TestTheNewestPublishesAnArchiveForThePlatform(t *testing.T) {
	feed := serve(t, http.StatusOK, `[
		{"tag_name":"v0.14.0","assets":[
			{"name":"SHA256SUMS"},
			{"name":"morzer_0.14.0_linux_amd64.tar.zst"},
			{"name":"morzer_0.14.0_windows_amd64.tar.zst"}]},
		{"tag_name":"v0.13.0","assets":[
			{"name":"morzer_0.13.0_linux_amd64.tar.zst"},
			{"name":"morzer_0.13.0_darwin_arm64.tar.zst"},
			{"name":"morzer_0.13.0_windows_amd64.zip"}]},
		{"tag_name":"v0.12.0","assets":[{"name":"morzer_0.12.0_darwin_arm64.tar.zst"}]}
	]`)

	for platform, want := range map[[2]string]string{
		{"linux", "amd64"}:   "0.14.0",
		{"darwin", "arm64"}:  "0.13.0",
		{"windows", "amd64"}: "0.13.0",
	} {
		newest, got, err := feed.Newest(context.Background(), platform[0], platform[1])
		require.NoError(t, err, platform)
		assert.Equal(t, "0.14.0", newest.Version.String(), platform)
		assert.Equal(t, want, got.Version.String(), platform)
		assert.Equal(t, "https://github.com/morzecrew/morzer/releases/tag/v"+want, got.URL, platform)
	}

	_, _, err := feed.Newest(context.Background(), "linux", "arm64")
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Equal(t, "no published release carries an archive for linux/arm64", domain.AsError(err).Message,
		"a feed with releases, none for this platform, says so rather than that it lists none")
}

// A feed that cannot answer is an error, never a release.
func TestAFeedThatCannotAnswerIsAnError(t *testing.T) {
	cases := map[string]struct {
		status int
		body   string
		want   string
	}{
		"rate limited":         {http.StatusForbidden, `{"message":"API rate limit exceeded"}`, "60 unauthenticated requests"},
		"failing":              {http.StatusBadGateway, ``, "answered 502"},
		"not a list":           {http.StatusOK, `{"tag_name":"v0.12.0"}`, "not a release list"},
		"no published release": {http.StatusOK, `[{"tag_name":"v0.13.0-rc.1","prerelease":true}]`, "no published release"},
		"an empty list":        {http.StatusOK, `[]`, "no published release"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := serve(t, tc.status, tc.body).Newest(context.Background(), "linux", "amd64")
			require.Error(t, err)
			e := domain.AsError(err)
			assert.Contains(t, e.Message+" "+e.Hint, tc.want)
			assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "a feed failure is a validation error")
		})
	}
}

func TestAnUnreachableFeedIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, _, err := github.At(srv.URL, srv.URL, srv.Client()).Newest(context.Background(), "linux", "amd64")
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "cannot reach the release feed")
}

// Download fetches the release's three files from under its tag, and a file
// the release does not carry is an error that says to check the version.
func TestDownloadFetchesTheReleasesThreeFiles(t *testing.T) {
	v := domain.MustParseVersion("0.13.0")
	files := map[string]string{
		"/v0.13.0/" + ports.ManagerArchive(v): "archive",
		"/v0.13.0/" + ports.SumsFileName:      "0000  " + ports.ManagerArchive(v) + "\n",
		"/v0.13.0/" + ports.SignatureFileName: "signature",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	feed := github.At(srv.URL, srv.URL, srv.Client())

	dir := t.TempDir()
	require.NoError(t, feed.Download(context.Background(), v, dir))
	for path, body := range files {
		got, err := os.ReadFile(filepath.Join(dir, filepath.Base(path)))
		require.NoError(t, err)
		assert.Equal(t, body, string(got))
	}

	err := feed.Download(context.Background(), domain.MustParseVersion("0.9.9"), t.TempDir())
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "404")
	assert.Contains(t, domain.AsError(err).Hint, "check the version is published")
}

// A release whose sums list no archive for this machine, as one without
// macOS's acceptance record lists none for darwin, is refused by name rather
// than reported as a missing file, and nothing is fetched for it.
func TestDownloadRefusesAReleaseWithNoArchiveForThisMachine(t *testing.T) {
	v := domain.MustParseVersion("0.13.0")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0.13.0/" + ports.SumsFileName:
			_, _ = w.Write([]byte("0000 *morzer_0.13.0_nonesuch_amd64.tar.zst\n"))
		case "/v0.13.0/" + ports.ManagerArchive(v):
			t.Error("an archive the sums do not list was fetched")
		default:
			_, _ = w.Write([]byte("a file"))
		}
	}))
	t.Cleanup(srv.Close)

	err := github.At(srv.URL, srv.URL, srv.Client()).Download(context.Background(), v, t.TempDir())

	require.ErrorIs(t, err, domain.ErrValidation)
	require.ErrorIs(t, err, ports.ErrManagerNotPublished)
	assert.Equal(t, "release 0.13.0 publishes no archive for "+runtime.GOOS+"/"+runtime.GOARCH, domain.AsError(err).Message)
	assert.Contains(t, domain.AsError(err).Hint, "--to")
}

// A release's post-quantum signature set is fetched beside its signature, and
// only a 404 is a release without one (RFC 0078 D13): a rate limit or a server
// error is never read as no signature.
func TestDownloadFetchesTheSignatureSetWhenPublished(t *testing.T) {
	v := domain.MustParseVersion("0.13.0")
	sets := "/v0.13.0/" + ports.ManagerSignaturesFileName
	feed := func(t *testing.T, status int) *github.Feed {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v0.13.0/" + ports.SumsFileName:
				_, _ = w.Write([]byte("0000  " + ports.ManagerArchive(v) + "\n"))
			case sets:
				w.WriteHeader(status)
				_, _ = w.Write([]byte("set"))
			default:
				_, _ = w.Write([]byte("a file"))
			}
		}))
		t.Cleanup(srv.Close)
		return github.At(srv.URL, srv.URL, srv.Client())
	}

	t.Run("published", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, feed(t, http.StatusOK).Download(context.Background(), v, dir))
		got, err := os.ReadFile(filepath.Join(dir, ports.ManagerSignaturesFileName))
		require.NoError(t, err)
		assert.Equal(t, "set", string(got))
	})
	t.Run("not published", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, feed(t, http.StatusNotFound).Download(context.Background(), v, dir))
		assert.NoFileExists(t, filepath.Join(dir, ports.ManagerSignaturesFileName))
		assert.FileExists(t, filepath.Join(dir, ports.ManagerArchive(v)))
	})
	for _, status := range []int{http.StatusTooManyRequests, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			err := feed(t, status).Download(context.Background(), v, t.TempDir())
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Message, ports.ManagerSignaturesFileName)
		})
	}
}
