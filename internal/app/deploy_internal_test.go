package app

import (
	"context"
	"errors"
	"testing"

	"github.com/badilhq/badil/internal/catalog"
	"github.com/badilhq/badil/internal/forge"
	"github.com/badilhq/badil/internal/forge/github/githubtest"
	"github.com/badilhq/badil/internal/lifecycle"
)

// errApplied is the error of the deployFake's Apply: a deploy that reaches
// it passed every check before the gitops write.
var errApplied = errors.New("apply reached")

// deployFake is the store and forge of an App deploying. Its catalog holds
// front, on acme/front, and api, on acme/api, unless noCatalog is set (no
// badil.yaml) or catalogErr fails its read. GetPullRequest returns pr and
// counts its calls; Apply fails with errApplied. Methods it does not define
// panic.
type deployFake struct {
	Store
	forge.Forge
	githubtest.URLs

	noCatalog  bool
	catalogErr error
	pr         forge.PullRequest
	prReads    int
}

func (f *deployFake) FetchServiceCatalog(context.Context) (*catalog.Catalog, error) {
	switch {
	case f.catalogErr != nil:
		return nil, f.catalogErr
	case f.noCatalog:
		return nil, lifecycle.ErrNotFound
	}
	return catalog.Parse([]byte("services:\n" +
		"  front: {repo: https://github.com/acme/front.git}\n" +
		"  api: {repo: https://github.com/Acme/API.git}\n"))
}

func (f *deployFake) GetPullRequest(context.Context, string, int) (*forge.PullRequest, error) {
	f.prReads++
	pr := f.pr
	return &pr, nil
}

func (*deployFake) Apply(context.Context, lifecycle.Op) (lifecycle.Result, error) {
	return lifecycle.Result{}, errApplied
}

func (f *deployFake) ParseRepoURL(u string) (string, bool) { return f.URLs.ParseRepoURL(u) }

func (f *deployFake) ParsePRURL(u string) (string, int, bool) { return f.URLs.ParsePRURL(u) }

func (f *deployFake) CommitURL(repo, sha string) string { return f.URLs.CommitURL(repo, sha) }

// frontPR is acme/front#7 from the branch feature, from a fork when fork is
// set.
func frontPR(fork bool) forge.PullRequest {
	head := "acme/front"
	if fork {
		head = "forker/front"
	}
	return forge.PullRequest{
		Open: true, HeadRef: "feature", HeadSHA: "abc", Author: "octocat",
		URL: "https://github.com/acme/front/pull/7", Repo: "acme/front", HeadRepo: head, Number: 7,
	}
}

func TestRepoHasService(t *testing.T) {
	cases := []struct {
		name string
		fake *deployFake
		repo string
		want bool
	}{
		{"match", &deployFake{}, "acme/front", true},
		{"match ignoring case", &deployFake{}, "ACME/Front", true},
		{"match of a mixed-case repo", &deployFake{}, "acme/api", true},
		{"no match", &deployFake{}, "acme/other", false},
		{"no badil.yaml", &deployFake{noCatalog: true}, "acme/front", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := New(Config{Store: tc.fake, Forge: tc.fake}).RepoHasService(t.Context(), tc.repo)
			if err != nil || got != tc.want {
				t.Errorf("RepoHasService(%q) = %v, %v; want %v, nil", tc.repo, got, err, tc.want)
			}
		})
	}
	t.Run("read error", func(t *testing.T) {
		readErr := errors.New("clone unreadable")
		f := &deployFake{catalogErr: readErr}
		if got, err := New(Config{Store: f, Forge: f}).RepoHasService(t.Context(), "acme/front"); got ||
			!errors.Is(err, readErr) {
			t.Errorf("RepoHasService = %v, %v; want false, %v", got, err, readErr)
		}
	})
}

func TestDeploy_CallerRepo(t *testing.T) {
	cases := []struct {
		name, service, callerRepo string
		fork                      bool
		want                      error
		wantPRReads               int
	}{
		{name: "other repo's service", service: "front", callerRepo: "acme/api", want: ErrServiceRepoNotCaller},
		{
			name:        "fork PR",
			service:     "front",
			callerRepo:  "Acme/Front",
			fork:        true,
			want:        ErrForkPullRequest,
			wantPRReads: 1,
		},
		{name: "unknown service", service: "nope", callerRepo: "acme/api", want: ErrServiceNotInCatalog},
		{name: "own same-repo PR", service: "front", callerRepo: "acme/front", want: errApplied, wantPRReads: 1},
		{name: "own repo ignoring case", service: "front", callerRepo: "Acme/FRONT", want: errApplied, wantPRReads: 1},
		{name: "no caller repo, fork PR", service: "front", fork: true, want: errApplied, wantPRReads: 1},
		{name: "no caller repo, other repo", service: "api", want: errApplied, wantPRReads: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &deployFake{pr: frontPR(tc.fork)}
			out, err := New(Config{Store: f, Forge: f}).Deploy(t.Context(), DeployRequest{
				Service: tc.service, CommitSha: "abc", PRNumber: 7, WorkflowRunURL: "https://ci.example.test/1",
				CallerRepo: tc.callerRepo,
			})
			if !errors.Is(err, tc.want) {
				t.Errorf("Deploy error = %v, want %v", err, tc.want)
			}
			var forkErr *ForkPullRequestError
			if errors.Is(tc.want, ErrForkPullRequest) &&
				(!errors.As(err, &forkErr) || forkErr.Repo != "acme/front" || forkErr.Number != 7) {
				t.Errorf("Deploy error = %#v, want a *ForkPullRequestError for acme/front#7", err)
			}
			if f.prReads != tc.wantPRReads {
				t.Errorf("pull request reads = %d, want %d", f.prReads, tc.wantPRReads)
			}
			if !errors.Is(tc.want, errApplied) && out != (DeployOutcome{}) {
				t.Errorf("Deploy outcome = %+v, want a zero outcome", out)
			}
		})
	}
}
