package server

import (
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/badilhq/badil/internal/api"
	"github.com/badilhq/badil/internal/app"
	"github.com/badilhq/badil/internal/preview"
	"github.com/badilhq/badil/internal/status"
)

// nestedWebURL is the web URL of nestedGitops' forge.
const nestedWebURL = "https://gitlab.example.com"

// nestedGitops is a fakeGitops on a forge whose repositories are paths of
// any depth: repo URLs <nestedWebURL>/<path>[.git], pull request URLs
// <nestedWebURL>/<path>/-/merge_requests/<n>, paths of two or more segments
// returned as written.
type nestedGitops struct{ *fakeGitops }

func (nestedGitops) ParseRepoURL(u string) (string, bool) {
	path, ok := strings.CutPrefix(u, nestedWebURL+"/")
	path = strings.TrimSuffix(path, ".git")
	if !ok || !repoPath(path) {
		return "", false
	}
	return path, true
}

func (nestedGitops) ParsePRURL(u string) (string, int, bool) {
	rest, ok := strings.CutPrefix(u, nestedWebURL+"/")
	if !ok {
		return "", 0, false
	}
	path, n, ok := strings.Cut(rest, "/-/merge_requests/")
	number, err := strconv.Atoi(n)
	if !ok || err != nil || number < 1 || !repoPath(path) {
		return "", 0, false
	}
	return path, number, true
}

func (nestedGitops) CommitURL(repo, sha string) string {
	return nestedWebURL + "/" + repo + "/-/commit/" + sha
}

// nestedBadil is a catalog of one service on a nested project.
const nestedBadil = `services:
  backend-1:
    repo: https://gitlab.example.com/Acme/Platform/backend-1.git
`

// nested42 is the merge request 42 of acme/platform/backend-1.
const nested42 = nestedWebURL + "/acme/platform/backend-1/-/merge_requests/42"

// newNestedServer returns a read server over fg on the nested-path forge,
// whose waits answer at once.
func newNestedServer(t *testing.T, fg *fakeGitops) *Server {
	t.Helper()
	fg.open(t)
	f := nestedGitops{fg}
	s := NewServer(app.New(app.Config{Store: fg, Forge: f, FanOut: fakeFanOut(fg), Status: status.NewMemory()}),
		f, nil, "t", WithStatusToken(testStatusToken), WithReadToken(testReadToken))
	s.waitTimeout = time.Millisecond
	return s
}

func TestWait_NestedPath(t *testing.T) {
	s := newNestedServer(t, readFake(nestedBadil, pinnedEntry("backend-1", nested42)))

	got := waitFor(t, s, "/v1/wait?repo=ACME/Platform/Backend-1&pr=42")
	assertState(t, got, "progressing", "")
	if got.Slug != "feature-x" || got.SHA != statusSHA[:7] {
		t.Errorf("slug %q sha %q, want feature-x and %q", got.Slug, got.SHA, statusSHA[:7])
	}
	assertState(t, waitFor(t, s, "/v1/wait?repo=acme/platform/backend-1&pr=43"), "pending", "")
	assertState(t, waitFor(t, s, "/v1/wait?repo=acme/platform&pr=42"), "refused", "repo not in catalog")
}

func TestPreviews_NestedPathPin(t *testing.T) {
	s := newNestedServer(t, readFake(nestedBadil, pinnedEntry("backend-1", nested42)))

	got := decode[api.PreviewJSON](t, get(s, "/v1/previews/feature-x"), http.StatusOK)
	i := slices.IndexFunc(got.Services, func(e api.PreviewEntryJSON) bool { return e.Name == "backend-1" })
	if i < 0 || got.Services[i].Pinned == nil {
		t.Fatalf("GET /v1/previews/feature-x = %+v, want backend-1 pinned", got)
	}
	want := api.PRJSON{Repo: "acme/platform/backend-1", Number: 42, URL: nested42}
	if pr := got.Services[i].Pinned.PR; !reflect.DeepEqual(pr, want) {
		t.Errorf("pinned.pr = %+v, want %+v", pr, want)
	}
}

func TestPinnedJSON_NestedPath(t *testing.T) {
	entry := pinnedEntry("backend-1", nested42)
	got := pinnedJSON(nestedGitops{}.ParsePRURL, &entry)
	if got.PR.Repo != "acme/platform/backend-1" || got.PR.Number != 42 {
		t.Errorf("pinnedJSON pr = %+v, want acme/platform/backend-1#42", got.PR)
	}
	got = pinnedJSON(nestedGitops{}.ParsePRURL, &preview.ServiceEntry{
		CommitSha: "abc", Metadata: &preview.Metadata{PRURL: "https://github.com/acme/front/pull/7"},
	})
	if got.PR.Repo != "" || got.PR.Number != 0 {
		t.Errorf("pinnedJSON of another host's pr-url = %+v, want no repo nor number", got.PR)
	}
}
