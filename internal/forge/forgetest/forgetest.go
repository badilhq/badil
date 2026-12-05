package forgetest

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/forge"
)

// Logins and labels the suite arranges.
const (
	author       = "octocat"
	labelBug     = "bug"
	labelPreview = "preview"
	labelDemo    = "preview:demo"
)

// contract is one subtest of the suite, run on a new harness.
type contract struct {
	name string
	run  func(t *testing.T, h Harness)
}

// Run runs the conformance suite: one subtest per contract of the forge
// port, each on a harness newHarness returns for it.
func Run(t *testing.T, newHarness func(t *testing.T) Harness) {
	t.Helper()
	for _, c := range []contract{
		{"PullRequestRead", testPullRequestRead},
		{"ChangedFiles", testChangedFiles},
		{"OpenPullRequests", testOpenPullRequests},
		{"Labeller", testLabeller},
		{"WritePermission", testWritePermission},
		{"CommentUpsert", testCommentUpsert},
		{"URLs", testURLs},
		{"Webhooks", testWebhooks},
		{"BadSignature", testBadSignature},
		{"Provider", testProvider},
		{"CallerIdentity", testCallerIdentity},
		{"CallerIdentityUnavailable", testCallerIdentityUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.run(t, newHarness(t))
		})
	}
}

// arranged stops t when action failed: it skips t when the forge cannot
// express the action (ErrNotSupported), and fails it otherwise.
func arranged(t *testing.T, action string, err error) {
	t.Helper()
	switch {
	case err == nil:
	case errors.Is(err, ErrNotSupported):
		t.Skipf("%s: %v", action, err)
	default:
		t.Fatalf("%s: %v", action, err)
	}
}

// open opens pr on the harness repository.
func open(t *testing.T, h Harness, pr NewPullRequest) Opened {
	t.Helper()
	o, err := h.OpenPullRequest(t.Context(), pr)
	arranged(t, "open a pull request", err)
	return o
}

// closePR closes pull request number and returns the delivery.
func closePR(t *testing.T, h Harness, number int) *http.Request {
	t.Helper()
	d, err := h.ClosePullRequest(t.Context(), number)
	arranged(t, "close a pull request", err)
	return d
}

// parse parses delivery with the provider, failing t on an error.
func parse(t *testing.T, h Harness, delivery *http.Request) forge.Event {
	t.Helper()
	if delivery == nil {
		t.Fatal("the harness returned no delivery")
	}
	ev, err := h.Provider().ParseWebhook(delivery)
	if err != nil {
		t.Fatalf("ParseWebhook: %v", err)
	}
	return ev
}

// sameRepo reports whether got and want name the same repository: equal
// ignoring case.
func sameRepo(got, want string) bool {
	return strings.EqualFold(got, want)
}

// sameSet reports whether got and want hold the same strings, in any order.
func sameSet(got, want []string) bool {
	return slices.Equal(sorted(got), sorted(want))
}

// sorted returns a sorted copy of s, never nil.
func sorted(s []string) []string {
	out := append([]string{}, s...)
	slices.Sort(out)
	return out
}
