package preview_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/preview"
)

// prForge parses the pull request URLs of a forge on webURL, for tests that
// need a preview.PRURLParser without a forge adapter.
type prForge struct {
	webURL string
}

// ParsePRURL returns the path owner/repo and number of u when u is exactly
// <webURL>/<owner>/<repo>/pull/<n>, n a positive integer; ok false for any
// other URL.
func (f prForge) ParsePRURL(u string) (string, int, bool) {
	path, ok := strings.CutPrefix(u, f.webURL+"/")
	if !ok {
		return "", 0, false
	}
	parts := strings.Split(path, "/")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] != "pull" {
		return "", 0, false
	}
	number, err := strconv.Atoi(parts[3])
	if err != nil || number < 1 {
		return "", 0, false
	}
	return parts[0] + "/" + parts[1], number, true
}

// CommitURL returns <webURL>/<repo>/commit/<sha>.
func (f prForge) CommitURL(repo, sha string) string {
	return f.webURL + "/" + repo + "/commit/" + sha
}

// githubForge returns the pull request URL rule of a forge on webURL.
func githubForge(t *testing.T, webURL string) prForge {
	t.Helper()
	return prForge{webURL: webURL}
}

// parsePR is the pull request URL rule on https://github.com.
func parsePR(t *testing.T) preview.PRURLParser {
	t.Helper()
	return githubForge(t, "https://github.com").ParsePRURL
}

// commitLink is the commit URL rule on https://github.com.
func commitLink(t *testing.T) preview.CommitURLFunc {
	t.Helper()
	return githubForge(t, "https://github.com").CommitURL
}

// nestedForge is a forge on webURL whose repositories are paths of any depth
// (group/sub/project): its pull request URLs are
// <webURL>/<path>/-/merge_requests/<n> and its commit URLs
// <webURL>/<path>/-/commit/<sha>.
type nestedForge struct {
	webURL string
}

// ParsePRURL returns the path and number of u when u is exactly
// <webURL>/<path>/-/merge_requests/<n>, path of two or more non-empty
// segments and n a positive integer; ok false for any other URL.
func (f nestedForge) ParsePRURL(u string) (string, int, bool) {
	rest, ok := strings.CutPrefix(u, f.webURL+"/")
	if !ok {
		return "", 0, false
	}
	path, n, ok := strings.Cut(rest, "/-/merge_requests/")
	if !ok {
		return "", 0, false
	}
	segments := strings.Split(path, "/")
	for _, s := range segments {
		if s == "" {
			return "", 0, false
		}
	}
	number, err := strconv.Atoi(n)
	if len(segments) < 2 || err != nil || number < 1 {
		return "", 0, false
	}
	return path, number, true
}

// CommitURL returns <webURL>/<repo>/-/commit/<sha>.
func (f nestedForge) CommitURL(repo, sha string) string {
	return f.webURL + "/" + repo + "/-/commit/" + sha
}

// gitlab is a nested-path forge on https://gitlab.example.com.
var gitlab = nestedForge{webURL: "https://gitlab.example.com"} //nolint:gochecknoglobals // test fixture
