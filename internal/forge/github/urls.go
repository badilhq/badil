package github

import (
	"strconv"
	"strings"
)

// ParseRepoURL returns the lowercased path owner/repo of u when u,
// lowercased and without a trailing "/" then ".git", is
// <web URL>/<owner>/<repo>. Any other URL (another host, SSH, a deeper path)
// returns ok false.
func (f *Forge) ParseRepoURL(u string) (string, bool) {
	path, ok := strings.CutPrefix(normalizeRepoURL(u), f.webURL+"/")
	if !ok {
		return "", false
	}
	if _, _, split := splitRepo(path); !split {
		return "", false
	}
	return path, true
}

// ParsePRURL returns the path owner/repo, as written, and the number of u
// when u starts with <web URL>/<owner>/<repo>/pull/<number>, scheme and host
// compared case-sensitively. Trailing path segments (e.g. /files) are
// ignored.
func (f *Forge) ParsePRURL(u string) (string, int, bool) {
	m := f.prURL.FindStringSubmatch(u)
	if m == nil {
		return "", 0, false
	}
	number, err := strconv.Atoi(m[3])
	if err != nil {
		return "", 0, false
	}
	return m[1] + "/" + m[2], number, true
}

// normalizeRepoURL lowercases url and removes a trailing "/" then ".git".
func normalizeRepoURL(url string) string {
	u := strings.ToLower(url)
	u = strings.TrimSuffix(u, "/")
	return strings.TrimSuffix(u, ".git")
}
