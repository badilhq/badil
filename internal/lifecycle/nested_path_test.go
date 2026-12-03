package lifecycle_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/forge"
	"github.com/badilhq/badil/internal/lifecycle"
	"github.com/badilhq/badil/internal/metrics"
	"github.com/badilhq/badil/internal/preview"
)

// nestedWebURL is the web URL of nestedFake's forge.
const nestedWebURL = "https://gitlab.example.com"

// nestedFake is a reconcileFake on a forge whose repositories are paths of
// any depth: repo URLs <nestedWebURL>/<path>[.git], pull request URLs
// <nestedWebURL>/<path>/-/merge_requests/<n>, paths of two or more segments
// returned as written.
type nestedFake struct{ *reconcileFake }

func (nestedFake) ParseRepoURL(u string) (string, bool) {
	path, ok := strings.CutPrefix(u, nestedWebURL+"/")
	path = strings.TrimSuffix(path, ".git")
	if !ok || !nestedPath(path) {
		return "", false
	}
	return path, true
}

func (nestedFake) ParsePRURL(u string) (string, int, bool) {
	rest, ok := strings.CutPrefix(u, nestedWebURL+"/")
	if !ok {
		return "", 0, false
	}
	path, n, ok := strings.Cut(rest, "/-/merge_requests/")
	number, err := strconv.Atoi(n)
	if !ok || err != nil || number < 1 || !nestedPath(path) {
		return "", 0, false
	}
	return path, number, true
}

func (nestedFake) CommitURL(repo, sha string) string {
	return nestedWebURL + "/" + repo + "/-/commit/" + sha
}

// nestedPath reports whether path has two or more non-empty segments.
func nestedPath(path string) bool {
	segments := strings.Split(path, "/")
	return len(segments) >= 2 && !slices.Contains(segments, "")
}

// nestedListed is the open merge request Acme/Platform/front!number on branch
// feature/<number>, at head sha, with labels.
func nestedListed(number int, sha string, labels ...string) forge.PullRequest {
	n := strconv.Itoa(number)
	return forge.PullRequest{
		Open:     true,
		HeadRef:  "feature/" + n,
		HeadSHA:  sha,
		Author:   "octocat",
		URL:      nestedWebURL + "/Acme/Platform/front/-/merge_requests/" + n,
		Labels:   labels,
		Repo:     "Acme/Platform/front",
		HeadRepo: "Acme/Platform/front",
		Number:   number,
	}
}

func TestPRKey(t *testing.T) {
	for _, tc := range []struct {
		t    lifecycle.Target
		want string
	}{
		{lifecycle.Target{Repo: "Acme/Backend-1", Number: 42}, "acme/backend-1#42"},
		{lifecycle.Target{Repo: "Acme/Platform/Backend-1", Number: 42}, "acme/platform/backend-1#42"},
	} {
		if got := lifecycle.PRKey(tc.t); got != tc.want {
			t.Errorf("PRKey(%+v) = %q, want %q", tc.t, got, tc.want)
		}
	}
}

// TestCatchUp_NestedPath runs a catch-up on a forge with nested paths: the
// catalog's repo is listed once by its path, a PR pinned at its head is
// matched by its pr-url whatever the letter case, the expiry records are
// read and pruned by lowercased <path>#<number> keys.
func TestCatchUp_NestedPath(t *testing.T) {
	capture := captureLogs(t)
	pinnedPR := nestedListed(1, "s1", "preview")
	expiredPR := nestedListed(2, "s2", "preview")
	open := nestedListed(3, "s3", "preview")
	unlabelled := nestedListed(4, "s4", "bug")
	pin := pinnedBy("front", nestedWebURL+"/acme/platform/FRONT/-/merge_requests/1")
	pin.CommitSha = "s1"
	f := &reconcileFake{
		Metrics: metrics.New(),
		badil: `services:
  front:
    repo: https://gitlab.example.com/Acme/Platform/front.git
  api:
    repo: https://gitlab.example.com/acme/platform/FRONT
`,
		previews: map[string]*preview.Values{"feature-1": values(pin)},
		openPRs: map[string][]forge.PullRequest{
			"Acme/Platform/front": {pinnedPR, expiredPR, open, unlabelled},
		},
	}
	f.open(t)
	expiry := newMapExpiry()
	ctx := context.Background()
	_ = expiry.Mark(ctx, "acme/platform/front#2", expiredPR.URL, "s2", now)
	for _, key := range []string{"acme/platform/front#4", "acme/platform/front#9", "acme/platform/gone#1", "acme/platform#4"} {
		_ = expiry.Mark(ctx, key, "", "x", now)
	}
	r := &reconciles{}
	lifecycle.NewCatchUp(
		lifecycle.CatchUpAPI{Store: f, Forge: nestedFake{f}, Recorder: f, Expiry: expiry}, r.reconcile,
	).Run(ctx)

	if want := []string{"Acme/Platform/front"}; !slices.Equal(f.listed, want) {
		t.Errorf("listed = %v, want %v", f.listed, want)
	}
	r.mu.Lock()
	jobs := slices.Clone(r.jobs)
	r.mu.Unlock()
	if len(jobs) != 1 || jobs[0].ev.Target != (lifecycle.Target{Repo: "Acme/Platform/front", Number: 3}) {
		t.Fatalf("reconciled = %+v, want one reconcile of Acme/Platform/front#3", jobs)
	}
	assertCatchUpLogged(t, capture, map[string]int64{
		"repos": 1, "open_labelled": 3, "reconciled": 1, "skipped_pinned": 1,
	})
	if got := catchUpInt(t, capture, "skipped_expired"); got != 1 {
		t.Errorf("catch-up skipped_expired = %d, want 1", got)
	}
	for key, want := range map[string]bool{
		"acme/platform/front#2": true,  // listed open, expired at its head
		"acme/platform/front#4": true,  // listed open (unlabelled counts)
		"acme/platform/front#9": false, // its repo listed, it is not open any more
		"acme/platform/gone#1":  false, // not a catalog repo
		"acme/platform#4":       false, // the parent group is not a catalog repo
	} {
		if _, ok := expiry.record(key); ok != want {
			t.Errorf("record of %s kept = %v, want %v", key, ok, want)
		}
	}
}
