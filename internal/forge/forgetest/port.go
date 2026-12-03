package forgetest

import (
	"cmp"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/forge"
)

// missingNumber is a pull request number no harness opens.
const missingNumber = 999999

// testPullRequestRead checks GetPullRequest on an open, a closed and a fork
// pull request, and forge.ErrNotFound for a number that does not exist.
func testPullRequestRead(t *testing.T, h Harness) {
	read := func(t *testing.T, pr NewPullRequest, closed bool) {
		t.Helper()
		o := open(t, h, pr)
		if closed {
			closePR(t, h, o.Number)
		}
		got, err := h.Provider().GetPullRequest(t.Context(), h.Repo(), o.Number)
		if err != nil {
			t.Fatalf("GetPullRequest: %v", err)
		}
		checkPullRequest(t, h, got, pr, o)
		if got.Open == closed {
			t.Errorf("Open = %v, want %v", got.Open, !closed)
		}
	}
	t.Run("open", func(t *testing.T) {
		read(t, NewPullRequest{HeadRef: "conformance/open", Author: author, Labels: []string{labelBug, labelPreview}},
			false)
	})
	t.Run("closed", func(t *testing.T) {
		read(t, NewPullRequest{HeadRef: "conformance/closed", Author: author}, true)
	})
	t.Run("fork", func(t *testing.T) {
		read(t, NewPullRequest{HeadRef: "conformance/fork", Author: "forker", Fork: true}, false)
	})
	t.Run("not found", func(t *testing.T) {
		_, err := h.Provider().GetPullRequest(t.Context(), h.Repo(), missingNumber)
		if !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("GetPullRequest(%d) error = %v, want forge.ErrNotFound", missingNumber, err)
		}
	})
}

// checkPullRequest checks every field but Open of got, pull request o
// opened as want.
func checkPullRequest(t *testing.T, h Harness, got *forge.PullRequest, want NewPullRequest, o Opened) {
	t.Helper()
	if got.Number != o.Number || got.HeadRef != want.HeadRef || got.HeadSHA != o.HeadSHA ||
		got.Author != want.Author {
		t.Errorf("number, head ref, head SHA, author = %d, %q, %q, %q; want %d, %q, %q, %q",
			got.Number, got.HeadRef, got.HeadSHA, got.Author, o.Number, want.HeadRef, o.HeadSHA, want.Author)
	}
	if !sameSet(got.Labels, want.Labels) {
		t.Errorf("Labels = %q, want %q", got.Labels, want.Labels)
	}
	if !sameRepo(got.Repo, h.Repo()) {
		t.Errorf("Repo = %q, want %q", got.Repo, h.Repo())
	}
	if got.HeadRepo == "" || got.Fork() != want.Fork {
		t.Errorf("HeadRepo = %q (Fork %v), want a path with Fork %v", got.HeadRepo, got.Fork(), want.Fork)
	}
	repo, number, ok := h.Provider().ParsePRURL(got.URL)
	if !ok || !sameRepo(repo, h.Repo()) || number != o.Number {
		t.Errorf("ParsePRURL(URL %q) = %q, %d, %v; want %q, %d, true", got.URL, repo, number, ok, h.Repo(), o.Number)
	}
}

// testChangedFiles checks ListChangedFiles on a small pull request with a
// rename: every file, the rename's previous path, and complete.
func testChangedFiles(t *testing.T, h Harness) {
	want := []forge.ChangedFile{
		{Filename: "app/main.go"},
		{Filename: "docs/new.md", PreviousFilename: "docs/old.md"},
	}
	o := open(t, h, NewPullRequest{HeadRef: "conformance/files", Author: author, Files: want})
	got, complete, err := h.Provider().ListChangedFiles(t.Context(), h.Repo(), o.Number)
	if err != nil {
		t.Fatalf("ListChangedFiles: %v", err)
	}
	byName := func(a, b forge.ChangedFile) int { return cmp.Compare(a.Filename, b.Filename) }
	got = slices.Clone(got)
	slices.SortFunc(got, byName)
	if !slices.Equal(got, want) || !complete {
		t.Errorf("ListChangedFiles = %+v, complete %v; want %+v, complete true", got, complete, want)
	}
}

// testOpenPullRequests checks that ListOpenPullRequests lists the open pull
// requests, with the fields the core reads, and not a closed one.
func testOpenPullRequests(t *testing.T, h Harness) {
	prs := map[string]NewPullRequest{
		"a": {HeadRef: "conformance/list-a", Author: author},
		"b": {HeadRef: "conformance/list-b", Author: author},
		"c": {HeadRef: "conformance/list-c", Author: author},
	}
	opened := map[string]Opened{}
	for _, k := range []string{"a", "b", "c"} {
		opened[k] = open(t, h, prs[k])
	}
	closePR(t, h, opened["b"].Number)

	list, err := h.Provider().ListOpenPullRequests(t.Context(), h.Repo())
	if err != nil {
		t.Fatalf("ListOpenPullRequests: %v", err)
	}
	listed := map[int]forge.PullRequest{}
	for _, pr := range list {
		if !pr.Open {
			t.Errorf("listed pull request %d is not open", pr.Number)
		}
		listed[pr.Number] = pr
	}
	if _, ok := listed[opened["b"].Number]; ok {
		t.Errorf("closed pull request %d listed", opened["b"].Number)
	}
	for _, k := range []string{"a", "c"} {
		o := opened[k]
		pr, ok := listed[o.Number]
		if !ok {
			t.Errorf("open pull request %d not listed", o.Number)
			continue
		}
		if pr.HeadRef != prs[k].HeadRef || pr.HeadSHA != o.HeadSHA || !sameRepo(pr.Repo, h.Repo()) {
			t.Errorf("listed %d = %+v, want head %q at %q in %q", o.Number, pr, prs[k].HeadRef, o.HeadSHA, h.Repo())
		}
	}
}

// testLabeller checks that LabelledBy returns who last added one of the
// given labels, and none when no given label was added.
func testLabeller(t *testing.T, h Harness) {
	o := open(t, h, NewPullRequest{HeadRef: "conformance/labeller", Author: author})
	for _, l := range []struct{ label, sender string }{
		{labelPreview, "alice"}, {labelDemo, "bob"}, {"docs", "carol"},
	} {
		_, err := h.AddLabel(t.Context(), o.Number, l.label, l.sender)
		arranged(t, "add a label", err)
	}
	for _, tc := range []struct {
		labels       []string
		login, label string
		found        bool
	}{
		{[]string{labelDemo, labelPreview}, "bob", labelDemo, true},
		{[]string{labelPreview}, "alice", labelPreview, true},
		{[]string{"absent"}, "", "", false},
	} {
		login, label, found, err := h.Provider().LabelledBy(t.Context(), h.Repo(), o.Number, tc.labels)
		if err != nil || login != tc.login || label != tc.label || found != tc.found {
			t.Errorf("LabelledBy(%q) = %q, %q, %v, %v; want %q, %q, %v, nil",
				tc.labels, login, label, found, err, tc.login, tc.label, tc.found)
		}
	}
}

// testWritePermission checks CanWrite for a writer, a reader and a login
// the forge does not know.
func testWritePermission(t *testing.T, h Harness) {
	for _, tc := range []struct {
		login string
		role  Role
		want  bool
	}{
		{"writer", RoleWrite, true},
		{"reader", RoleRead, false},
		{"stranger", RoleUnknown, false},
	} {
		t.Run(string(tc.role), func(t *testing.T) {
			arranged(t, "set a permission", h.SetPermission(t.Context(), tc.login, tc.role))
			got, err := h.Provider().CanWrite(t.Context(), h.Repo(), tc.login)
			if err != nil || got != tc.want {
				t.Errorf("CanWrite(%s) = %v, %v; want %v, nil", tc.login, got, err, tc.want)
			}
		})
	}
}

// testCommentUpsert checks that two UpsertComment calls leave one badil
// comment, with the latest body.
func testCommentUpsert(t *testing.T, h Harness) {
	o := open(t, h, NewPullRequest{HeadRef: "conformance/comment", Author: author})
	for _, body := range []string{"preview body one", "preview body two"} {
		if err := h.Provider().UpsertComment(t.Context(), h.Repo(), o.Number, body); err != nil {
			t.Fatalf("UpsertComment(%q): %v", body, err)
		}
	}
	comments, err := h.BadilComments(t.Context(), o.Number)
	arranged(t, "read badil's comments", err)
	if len(comments) != 1 || !strings.Contains(comments[0], "preview body two") ||
		strings.Contains(comments[0], "preview body one") {
		t.Errorf("badil's comments = %q, want one with the latest body", comments)
	}
}

// testURLs checks ParseRepoURL on the harness URL and its .git,
// trailing-slash and upper-case forms, ParsePRURL on a pull request's URL,
// and CommitURL.
func testURLs(t *testing.T, h Harness) {
	f := h.Provider()
	base := strings.TrimSuffix(strings.TrimSuffix(h.RepoURL(), "/"), ".git")
	for _, u := range []string{h.RepoURL(), base, base + ".git", base + "/", strings.ToUpper(base)} {
		if repo, ok := f.ParseRepoURL(u); !ok || !sameRepo(repo, h.Repo()) {
			t.Errorf("ParseRepoURL(%q) = %q, %v; want %q, true", u, repo, ok, h.Repo())
		}
	}

	o := open(t, h, NewPullRequest{HeadRef: "conformance/urls", Author: author})
	pr, err := f.GetPullRequest(t.Context(), h.Repo(), o.Number)
	if err != nil {
		t.Fatalf("GetPullRequest: %v", err)
	}
	if repo, number, ok := f.ParsePRURL(pr.URL); !ok || !sameRepo(repo, h.Repo()) || number != o.Number {
		t.Errorf("ParsePRURL(%q) = %q, %d, %v; want %q, %d, true", pr.URL, repo, number, ok, h.Repo(), o.Number)
	}

	const sha = "0123456789abcdef0123456789abcdef01234567"
	repoURL, err := url.Parse(base)
	if err != nil {
		t.Fatalf("harness URL %q: %v", base, err)
	}
	commit := f.CommitURL(h.Repo(), sha)
	u, err := url.Parse(commit)
	if err != nil || !u.IsAbs() || !strings.EqualFold(u.Host, repoURL.Host) || !strings.Contains(commit, sha) {
		t.Errorf("CommitURL = %q, want an absolute URL on %s containing %s", commit, repoURL.Host, sha)
	}
}

// testBadSignature checks that a delivery with a wrong signature is
// forge.ErrUnverified with a zero Event.
func testBadSignature(t *testing.T, h Harness) {
	d, err := h.BadSignature(t.Context())
	arranged(t, "send a delivery with a bad signature", err)
	ev, err := h.Provider().ParseWebhook(d)
	if !errors.Is(err, forge.ErrUnverified) || !reflect.DeepEqual(ev, forge.Event{}) {
		t.Errorf("ParseWebhook = %+v, %v; want a zero Event and forge.ErrUnverified", ev, err)
	}
}

// testProvider checks the provider's name, commit identity and git
// username.
func testProvider(t *testing.T, h Harness) {
	p := h.Provider()
	if name := p.Name(); name == "" || name == "." || name == ".." || url.PathEscape(name) != name {
		t.Errorf("Name() = %q, want a non-empty URL path segment", name)
	}
	name, email, err := p.CommitIdentity(t.Context())
	if err != nil || name == "" || email == "" {
		t.Errorf("CommitIdentity = %q, %q, %v; want a name and an email", name, email, err)
	}
	if p.GitUsername() == "" {
		t.Error("GitUsername() is empty")
	}
}
