package github_test

import (
	"fmt"
	"net/http"
	"testing"

	gh "github.com/google/go-github/v71/github"

	forgegithub "github.com/badilhq/badil/internal/forge/github"
)

// The GitHub-only behaviour of the forge on the mock GitHub: paging, the
// marked comment and the App's installations. The forge-neutral contracts
// are checked by TestConformance.

// mustControl calls the mock's control API through h, failing t on an
// error.
func mustControl(t *testing.T, h *githubHarness, method, path string, body, out any) {
	t.Helper()
	if err := h.control(t.Context(), method, path, body, out); err != nil {
		t.Fatal(err)
	}
}

// stats returns the mock's API calls per route.
func stats(t *testing.T, h *githubHarness) map[string]int {
	t.Helper()
	var s map[string]int
	mustControl(t, h, http.MethodGet, "/_mock/stats", nil, &s)
	return s
}

// TestForgeOnMock_Paging checks that the list calls read every page of 100:
// 150 changed files, 103 open pull requests out of 105 and 121 labeled
// events.
func TestForgeOnMock_Paging(t *testing.T) {
	h := newGitHubHarness(t)
	ctx := t.Context()
	files := make([]map[string]string, 150)
	for i := range files {
		files[i] = map[string]string{"filename": fmt.Sprintf("f%d", i)}
	}
	mustControl(t, h, http.MethodPost, "/_mock/repos/acme/web/pulls",
		map[string]any{"head_ref": "b1", "head_sha": "s1", "author": "octocat", "files": files}, nil)
	for n := 2; n <= 105; n++ {
		mustControl(t, h, http.MethodPost, "/_mock/repos/acme/web/pulls",
			map[string]any{"head_ref": fmt.Sprintf("b%d", n), "head_sha": fmt.Sprintf("s%d", n)}, nil)
	}
	mustControl(t, h, http.MethodPost, pullPath(2, "/close"), nil, nil)
	mustControl(t, h, http.MethodPost, pullPath(104, "/close"), map[string]any{"merged": true}, nil)
	for i := range 120 {
		mustControl(t, h, http.MethodPost, pullPath(1, "/labels"),
			map[string]any{"name": fmt.Sprintf("l%d", i), "sender": "writer"}, nil)
	}
	mustControl(t, h, http.MethodPost, pullPath(1, "/labels"),
		map[string]any{"name": "preview", "sender": "triager"}, nil)

	got, complete, err := h.forge.ListChangedFiles(ctx, "acme/web", 1)
	if err != nil || !complete || len(got) != 150 || got[149].Filename != "f149" {
		t.Errorf("ListChangedFiles = %d files, complete %v, %v; want 150, complete", len(got), complete, err)
	}
	prs, err := h.forge.ListOpenPullRequests(ctx, "acme/web")
	if err != nil || len(prs) != 103 || prs[102].Number != 105 {
		t.Errorf("ListOpenPullRequests = %d PRs, %v; want 103 ending with 105", len(prs), err)
	}
	login, _, found, err := h.forge.LabelledBy(ctx, "acme/web", 1, []string{"preview"})
	if err != nil || !found || login != "triager" {
		t.Errorf("LabelledBy = %q, %v, %v; want triager, true", login, found, err)
	}

	s := stats(t, h)
	for route, want := range map[string]int{
		"GET /repos/{owner}/{repo}/pulls/{number}/files":   2,
		"GET /repos/{owner}/{repo}/pulls":                  2,
		"GET /repos/{owner}/{repo}/issues/{number}/events": 2,
	} {
		if s[route] != want {
			t.Errorf("%s pages read = %d, want %d", route, s[route], want)
		}
	}
}

// TestForgeOnMock_UpsertComment checks that badil's comment is the App
// bot's, carries the marker and is edited in place, and that a comment sent
// through the control API is not stored.
func TestForgeOnMock_UpsertComment(t *testing.T) {
	h := newGitHubHarness(t)
	ctx := t.Context()
	mustControl(t, h, http.MethodPost, "/_mock/repos/acme/web/pulls",
		map[string]any{"number": 1, "head_ref": "f", "head_sha": "s"}, nil)
	mustControl(t, h, http.MethodPost, pullPath(1, "/comments"),
		map[string]any{"user": "writer", "body": "/preview redeploy"}, nil)

	if err := h.forge.UpsertComment(ctx, "acme/web", 1, "first"); err != nil {
		t.Fatalf("UpsertComment create: %v", err)
	}
	var got []gh.IssueComment
	mustControl(t, h, http.MethodGet, pullPath(1, "/comments"), nil, &got)
	if len(got) != 1 || got[0].GetUser().GetLogin() != "badil-mock[bot]" {
		t.Fatalf("comments after create = %+v, want only badil's", got)
	}
	id := got[0].GetID()

	if err := h.forge.UpsertComment(ctx, "acme/web", 1, "second"); err != nil {
		t.Fatalf("UpsertComment edit: %v", err)
	}
	mustControl(t, h, http.MethodGet, pullPath(1, "/comments"), nil, &got)
	if len(got) != 1 || got[0].GetID() != id || got[0].GetBody() != "<!-- badil:preview -->\nsecond" {
		t.Fatalf("comments after edit = %+v, want comment %d edited to the marker and second", got, id)
	}
}

// TestForgeOnMock_ListInstallations checks the App's installations on the
// mock, read with the App JWT.
func TestForgeOnMock_ListInstallations(t *testing.T) {
	h := newGitHubHarness(t)
	app, err := forgegithub.NewApp(forgegithub.AppConfig{
		AppID:         h.settings.AppID,
		PrivateKey:    h.settings.PrivateKey,
		WebhookSecret: h.settings.WebhookSecret,
		APIURL:        h.settings.APIURL,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	insts, _, err := app.Client(app.AppsTransport()).Apps.ListInstallations(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListInstallations: %v", err)
	}
	if len(insts) != 1 || insts[0].GetID() != mockInstallation || insts[0].GetAccount().GetLogin() != "badil" ||
		insts[0].GetAccount().GetType() != "Organization" {
		t.Errorf("installations = %+v, want installation %d of badil", insts, mockInstallation)
	}
}
