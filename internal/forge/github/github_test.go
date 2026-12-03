package github_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	gh "github.com/google/go-github/v71/github"

	"github.com/badilhq/badil/internal/forge"
	forgegithub "github.com/badilhq/badil/internal/forge/github"
)

// newForge wires a go-github client to a httptest server. The trailing slash
// on BaseURL is required by go-github's URL resolution.
func newForge(t *testing.T, srv *httptest.Server) *forgegithub.Forge {
	t.Helper()
	u, err := url.Parse(srv.URL + "/")
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	c := gh.NewClient(nil)
	c.BaseURL = u
	c.UploadURL = u
	f, err := forgegithub.New(c, nil, 0, "https://github.com")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestGetPullRequest(t *testing.T) {
	const (
		head = `"head":{"ref":"feature/pricing","sha":"abc123","repo":{"full_name":"%s"}}`
		base = `"base":{"repo":{"full_name":"acme/backend-1"}}`
		rest = `"number":42,"user":{"login":"octocat"},"html_url":"https://github.com/acme/backend-1/pull/42","changed_files":3`
	)
	pr := func(open bool, headRepo string, labels ...string) *forge.PullRequest {
		if labels == nil {
			labels = []string{}
		}
		return &forge.PullRequest{
			Open:     open,
			HeadRef:  "feature/pricing",
			HeadSHA:  "abc123",
			Author:   "octocat",
			URL:      "https://github.com/acme/backend-1/pull/42",
			Labels:   labels,
			Repo:     "acme/backend-1",
			HeadRepo: headRepo,
			Number:   42,
		}
	}
	cases := []struct {
		name       string
		status     int
		body       string
		want       *forge.PullRequest
		wantErr    error
		wantAnyErr bool
	}{
		{
			name:   "open with labels",
			status: http.StatusOK,
			body: `{"state":"open",` + fmt.Sprintf(head, "acme/backend-1") + `,` + base + `,` + rest +
				`,"labels":[{"name":"preview"},{"name":"bug"}]}`,
			want: pr(true, "acme/backend-1", "preview", "bug"),
		},
		{
			name:   "closed",
			status: http.StatusOK,
			body:   `{"state":"closed",` + fmt.Sprintf(head, "acme/backend-1") + `,` + base + `,` + rest + `}`,
			want:   pr(false, "acme/backend-1"),
		},
		{
			name:   "fork head",
			status: http.StatusOK,
			body:   `{"state":"open",` + fmt.Sprintf(head, "octocat/backend-1") + `,` + base + `,` + rest + `}`,
			want:   pr(true, "octocat/backend-1"),
		},
		{name: "not found", status: http.StatusNotFound, body: `{"message":"Not Found"}`, wantErr: forge.ErrNotFound},
		{
			name: "unauthorized", status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`,
			wantErr: forge.ErrUnauthorized,
		},
		{
			name: "forbidden", status: http.StatusForbidden, body: `{"message":"Resource not accessible"}`,
			wantErr: forge.ErrUnauthorized,
		},
		{name: "server error", status: http.StatusInternalServerError, body: `{"message":"boom"}`, wantAnyErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := getPullRequest(t, tc.status, tc.body)
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if !strings.HasPrefix(err.Error(), tc.wantErr.Error()+": ") {
					t.Errorf("err = %q, want it to start with %q", err, tc.wantErr.Error()+": ")
				}
			case tc.wantAnyErr:
				if err == nil {
					t.Fatalf("GetPullRequest = %+v, nil; want an error", got)
				}
			case err != nil:
				t.Fatalf("GetPullRequest: %v", err)
			case !reflect.DeepEqual(got, tc.want):
				t.Errorf("GetPullRequest = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// getPullRequest calls GetPullRequest on acme/backend-1#42 against a server
// answering status and body.
func getPullRequest(t *testing.T, status int, body string) (*forge.PullRequest, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/acme/backend-1/pulls/42" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	return newForge(t, srv).GetPullRequest(context.Background(), "acme/backend-1", 42)
}

// pagedServer serves GET path, one page per entry of pages, linking each
// page to the next. Every request must carry per_page=100 and the values of
// query. A page that is "" answers 500.
func pagedServer(t *testing.T, path string, query url.Values, pages ...string) *httptest.Server {
	t.Helper()
	want := url.Values{"per_page": {"100"}}
	maps.Copy(want, query)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		for k := range want {
			if got := q.Get(k); got != want.Get(k) {
				t.Errorf("%s = %q, want %q", k, got, want.Get(k))
			}
		}
		page := 1
		if p := q.Get("page"); p != "" {
			_, _ = fmt.Sscan(p, &page)
		}
		if page < 1 || page > len(pages) || pages[page-1] == "" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"message":"boom"}`)
			return
		}
		if page < len(pages) {
			link := maps.Clone(want)
			link.Set("page", strconv.Itoa(page+1))
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, r.URL.Path, link.Encode()))
		}
		_, _ = io.WriteString(w, pages[page-1])
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListPullRequestFiles(t *testing.T) {
	srv := pagedServer(t, "/repos/acme/platform/pulls/42/files", nil,
		`[{"filename":"web/src/app.tsx","status":"modified"},`+
			`{"filename":"tools/x.go","status":"renamed","previous_filename":"api/x.go"}]`,
		`[{"filename":"docs/README.md","status":"added"}]`,
	)
	got, complete, err := newForge(t, srv).ListChangedFiles(context.Background(), "acme/platform", 42)
	if err != nil {
		t.Fatalf("ListChangedFiles: %v", err)
	}
	if !complete {
		t.Error("complete = false, want true")
	}
	want := []forge.ChangedFile{
		{Filename: "web/src/app.tsx"},
		{Filename: "tools/x.go", PreviousFilename: "api/x.go"},
		{Filename: "docs/README.md"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListChangedFiles = %+v, want %+v", got, want)
	}

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"message":"denied"}`)
			}))
			defer denied.Close()
			files, _, denyErr := newForge(t, denied).ListChangedFiles(context.Background(), "acme/platform", 42)
			if !errors.Is(denyErr, forge.ErrUnauthorized) {
				t.Fatalf("ListChangedFiles = %+v, %v; want %v", files, denyErr, forge.ErrUnauthorized)
			}
			if want := "forge: unauthorized: "; !strings.HasPrefix(denyErr.Error(), want) {
				t.Errorf("err = %q, want it to start with %q", denyErr, want)
			}
		})
	}
}

func TestListPullRequestFiles_FailingLaterPage(t *testing.T) {
	srv := pagedServer(t, "/repos/acme/platform/pulls/42/files", nil, `[{"filename":"web/src/app.tsx"}]`, "")
	got, _, err := newForge(t, srv).ListChangedFiles(context.Background(), "acme/platform", 42)
	if err == nil {
		t.Fatalf("ListChangedFiles = %+v, nil; want an error", got)
	}
	if got != nil {
		t.Errorf("files = %+v, want nil", got)
	}
}

// filesServer serves acme/platform#42 changing files files, listed 100 per
// page, with changedFiles as its changed_files, or prStatus on the PR read
// when it is not 200. It counts the PR reads in prReads.
func filesServer(t *testing.T, files, changedFiles, prStatus int, prReads *int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/platform/pulls/42":
			*prReads++
			w.WriteHeader(prStatus)
			_, _ = fmt.Fprintf(w, `{"number":42,"changed_files":%d}`, changedFiles)
		case "/repos/acme/platform/pulls/42/files":
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			page = max(page, 1)
			first, last := (page-1)*100, min(page*100, files)
			if last < files {
				next := r.URL.Query()
				next.Set("page", strconv.Itoa(page+1))
				w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, r.URL.Path, next.Encode()))
			}
			entries := make([]string, 0, max(last-first, 0))
			for i := first; i < last; i++ {
				entries = append(entries, fmt.Sprintf(`{"filename":"f%d"}`, i))
			}
			_, _ = io.WriteString(w, "["+strings.Join(entries, ",")+"]")
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListPullRequestFiles_Completeness(t *testing.T) {
	for _, tc := range []struct {
		name                string
		files, changedFiles int
		wantComplete        bool
		wantPRReads         int
	}{
		{"2999 files", 2999, 2999, true, 0},
		{"3000 files, changed_files 3000", 3000, 3000, true, 1},
		{"3000 files, changed_files 3001", 3000, 3001, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var prReads int
			srv := filesServer(t, tc.files, tc.changedFiles, http.StatusOK, &prReads)
			got, complete, err := newForge(t, srv).ListChangedFiles(context.Background(), "acme/platform", 42)
			if err != nil {
				t.Fatalf("ListChangedFiles: %v", err)
			}
			if len(got) != tc.files {
				t.Errorf("files = %d, want %d", len(got), tc.files)
			}
			if complete != tc.wantComplete {
				t.Errorf("complete = %v, want %v", complete, tc.wantComplete)
			}
			if prReads != tc.wantPRReads {
				t.Errorf("PR reads = %d, want %d", prReads, tc.wantPRReads)
			}
		})
	}

	t.Run("PR read fails", func(t *testing.T) {
		var prReads int
		srv := filesServer(t, 3000, 0, http.StatusUnauthorized, &prReads)
		got, _, err := newForge(t, srv).ListChangedFiles(context.Background(), "acme/platform", 42)
		if !errors.Is(err, forge.ErrUnauthorized) || got != nil {
			t.Fatalf("ListChangedFiles = %d files, %v; want nil, %v", len(got), err, forge.ErrUnauthorized)
		}
	})
}

// listedPR is a listed pull request of acme/platform, its head in headRepo.
func listedPR(number int, sha, headRepo, labels string) string {
	return fmt.Sprintf(`{"number":%d,"state":"open","html_url":"https://github.com/acme/platform/pull/%d",`+
		`"user":{"login":"octocat"},"labels":[%s],`+
		`"head":{"ref":"feature/%d","sha":"%s","repo":{"full_name":"%s"}},`+
		`"base":{"repo":{"full_name":"acme/platform"}}}`, number, number, labels, number, sha, headRepo)
}

func TestListOpenPullRequests(t *testing.T) {
	srv := pagedServer(t, "/repos/acme/platform/pulls", url.Values{"state": {"open"}},
		"["+listedPR(7, "aaa", "acme/platform", `{"name":"preview"}`)+","+
			listedPR(8, "bbb", "octocat/platform", "")+"]",
		"["+listedPR(9, "ccc", "acme/platform", `{"name":"preview:demo"},{"name":"bug"}`)+"]",
	)
	got, err := newForge(t, srv).ListOpenPullRequests(context.Background(), "acme/platform")
	if err != nil {
		t.Fatalf("ListOpenPullRequests: %v", err)
	}
	pr := func(number int, sha, headRepo string, labels ...string) forge.PullRequest {
		if labels == nil {
			labels = []string{}
		}
		return forge.PullRequest{
			Open:     true,
			HeadRef:  "feature/" + strconv.Itoa(number),
			HeadSHA:  sha,
			Author:   "octocat",
			URL:      "https://github.com/acme/platform/pull/" + strconv.Itoa(number),
			Labels:   labels,
			Repo:     "acme/platform",
			HeadRepo: headRepo,
			Number:   number,
		}
	}
	want := []forge.PullRequest{
		pr(7, "aaa", "acme/platform", "preview"),
		pr(8, "bbb", "octocat/platform"),
		pr(9, "ccc", "acme/platform", "preview:demo", "bug"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ListOpenPullRequests = %+v, want %+v", got, want)
	}
}

func TestListOpenPullRequests_FailingLaterPage(t *testing.T) {
	srv := pagedServer(t, "/repos/acme/platform/pulls", url.Values{"state": {"open"}},
		"["+listedPR(7, "aaa", "acme/platform", "")+"]", "")
	got, err := newForge(t, srv).ListOpenPullRequests(context.Background(), "acme/platform")
	if err == nil {
		t.Fatalf("ListOpenPullRequests = %+v, nil; want an error", got)
	}
	if got != nil {
		t.Errorf("pull requests = %+v, want nil", got)
	}
}

// labeled is a labeled issue event of label by actor.
func labeled(actor, label string) string {
	return fmt.Sprintf(`{"event":"labeled","actor":{"login":%q},"label":{"name":%q}}`, actor, label)
}

func TestLabelledBy(t *testing.T) {
	srv := pagedServer(
		t,
		"/repos/acme/platform/issues/42/events",
		nil,
		"["+labeled(
			"alice",
			"preview:demo",
		)+`,{"event":"unlabeled","actor":{"login":"bob"},"label":{"name":"preview:demo"}},`+
			labeled(
				"carol",
				"bug",
			)+"]",
		"["+labeled("dave", "preview:Demo")+`,{"event":"renamed","actor":{"login":"erin"}}]`,
	)
	f := newForge(t, srv)
	cases := []struct {
		name         string
		labels       []string
		login, label string
		found        bool
	}{
		{"newest match across pages", []string{"preview:demo", "preview:Demo"}, "dave", "preview:Demo", true},
		{"one label", []string{"preview:demo"}, "alice", "preview:demo", true},
		{"names compared exactly", []string{"PREVIEW:DEMO"}, "", "", false},
		{"no labels", nil, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			login, label, found, err := f.LabelledBy(context.Background(), "acme/platform", 42, tc.labels)
			if err != nil {
				t.Fatalf("LabelledBy: %v", err)
			}
			if login != tc.login || label != tc.label || found != tc.found {
				t.Errorf("LabelledBy = %q, %q, %v; want %q, %q, %v", login, label, found, tc.login, tc.label, tc.found)
			}
		})
	}
}

func TestLabelledBy_FailingLaterPage(t *testing.T) {
	srv := pagedServer(t, "/repos/acme/platform/issues/42/events", nil, "["+labeled("alice", "preview")+"]", "")
	login, _, found, err := newForge(
		t,
		srv,
	).LabelledBy(context.Background(), "acme/platform", 42, []string{"preview"})
	if err == nil {
		t.Fatalf("LabelledBy = %q, %v, nil; want an error", login, found)
	}
}

func TestCanWrite(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		want    bool
		wantErr error
	}{
		{
			name:   "write",
			status: http.StatusOK,
			body:   `{"permission":"write","role_name":"write","user":{"login":"alice","permissions":{"pull":true,"triage":true,"push":true}}}`,
			want:   true,
		},
		{
			name:   "maintain",
			status: http.StatusOK,
			body:   `{"permission":"write","role_name":"maintain","user":{"login":"alice","permissions":{"push":true,"maintain":true}}}`,
			want:   true,
		},
		{
			name:   "triage",
			status: http.StatusOK,
			body:   `{"permission":"read","role_name":"triage","user":{"login":"alice","permissions":{"pull":true,"triage":true,"push":false}}}`,
		},
		{
			name:   "bot",
			status: http.StatusOK,
			body:   `{"permission":"none","role_name":"","user":{"login":"github-actions[bot]","type":"Bot"}}`,
		},
		{name: "not a user", status: http.StatusNotFound, body: `{"message":"alice is not a user"}`},
		{name: "forbidden", status: http.StatusForbidden, body: `{"message":"denied"}`, wantErr: forge.ErrUnauthorized},
		{name: "server error", status: http.StatusInternalServerError, body: `{"message":"boom"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/repos/acme/platform/collaborators/alice/permission" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			got, err := newForge(t, srv).CanWrite(context.Background(), "acme/platform", "alice")
			switch {
			case tc.status >= http.StatusInternalServerError || tc.wantErr != nil:
				if err == nil || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
					t.Fatalf("CanWrite = %v, %v; want error %v", got, err, tc.wantErr)
				}
			case err != nil:
				t.Fatalf("CanWrite: %v", err)
			case got != tc.want:
				t.Errorf("CanWrite = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestNotOwnerRepoPath checks that a path that is not two non-empty segments
// names no GitHub repository: the read and write methods return
// forge.ErrNotFound and CanWrite false, without calling GitHub.
func TestNotOwnerRepoPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()
	f := newForge(t, srv)
	ctx := context.Background()
	for _, repo := range []string{"acme/platform/backend-1", "acme", "acme/", "/backend-1", ""} {
		t.Run(repo, func(t *testing.T) {
			if _, err := f.GetPullRequest(ctx, repo, 42); !errors.Is(err, forge.ErrNotFound) {
				t.Errorf("GetPullRequest error = %v, want %v", err, forge.ErrNotFound)
			}
			if _, _, err := f.ListChangedFiles(ctx, repo, 42); !errors.Is(err, forge.ErrNotFound) {
				t.Errorf("ListChangedFiles error = %v, want %v", err, forge.ErrNotFound)
			}
			if _, err := f.ListOpenPullRequests(ctx, repo); !errors.Is(err, forge.ErrNotFound) {
				t.Errorf("ListOpenPullRequests error = %v, want %v", err, forge.ErrNotFound)
			}
			if _, _, _, err := f.LabelledBy(ctx, repo, 42, []string{"preview"}); !errors.Is(err, forge.ErrNotFound) {
				t.Errorf("LabelledBy error = %v, want %v", err, forge.ErrNotFound)
			}
			if err := f.UpsertComment(ctx, repo, 42, "body"); !errors.Is(err, forge.ErrNotFound) {
				t.Errorf("UpsertComment error = %v, want %v", err, forge.ErrNotFound)
			}
			if ok, err := f.CanWrite(ctx, repo, "alice"); ok || err != nil {
				t.Errorf("CanWrite = %v, %v; want false, nil", ok, err)
			}
		})
	}
}
