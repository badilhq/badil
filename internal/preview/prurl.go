package preview

import "strings"

// PRURLParser returns the repository path and number of a pull request URL of
// the forge, ok false for any other URL: forge.Forge.ParsePRURL.
type PRURLParser func(string) (repo string, number int, ok bool)

// CommitURLFunc returns the web URL of commit sha of the repository path repo
// on the forge: forge.Forge.CommitURL.
type CommitURLFunc func(repo, sha string) string

// MatchesPR reports whether prURL is a pull request URL (parse) of
// repo#number, the repository paths compared case-insensitively.
func MatchesPR(parse PRURLParser, prURL, repo string, number int) bool {
	r, n, ok := parse(prURL)
	return ok && n == number && strings.EqualFold(r, repo)
}
