package forgetest

import (
	"net/http"
	"testing"

	"github.com/badilhq/badil/internal/forge"
)

// prDelivery arranges a pull request delivery on the harness: it returns
// the delivery and the pull request event ParseWebhook must give for it.
type prDelivery func(t *testing.T, h Harness) (*http.Request, forge.PullRequestEvent)

// testWebhooks checks the neutral event of each delivery the core acts on.
func testWebhooks(t *testing.T, h Harness) {
	for _, tc := range []struct {
		name    string
		arrange prDelivery
	}{
		{"opened", webhookOpened},
		{"updated with a new head", webhookNewHead},
		{"updated with a label added", webhookLabelAdded},
		{"updated with a label removed", webhookLabelRemoved},
		{"closed", webhookClosed},
		{"reopened", webhookReopened},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, want := tc.arrange(t, h)
			checkPullRequestEvent(t, h, parse(t, h, d), want)
		})
	}
	t.Run("comment", func(t *testing.T) { webhookComment(t, h) })
	t.Run("push", func(t *testing.T) { webhookPush(t, h, "refs/heads/"+h.DefaultBranch(), false) })
	t.Run("push deleting a ref", func(t *testing.T) { webhookPush(t, h, "refs/heads/conformance-gone", true) })
}

// openForWebhook opens a pull request with labels and returns it with the
// event its opened delivery gives, with action.
func openForWebhook(
	t *testing.T, h Harness, headRef, action string, labels ...string,
) (Opened, forge.PullRequestEvent) {
	t.Helper()
	o := open(t, h, NewPullRequest{HeadRef: headRef, Author: author, Labels: labels})
	return o, forge.PullRequestEvent{
		Repo: h.Repo(), Number: o.Number, Action: action, Labels: labels,
		HeadRef: headRef, HeadSHA: o.HeadSHA, Author: author,
	}
}

func webhookOpened(t *testing.T, h Harness) (*http.Request, forge.PullRequestEvent) {
	o, want := openForWebhook(t, h, "conformance/opened", forge.ActionOpened, labelBug)
	return o.Delivery, want
}

func webhookNewHead(t *testing.T, h Harness) (*http.Request, forge.PullRequestEvent) {
	o, want := openForWebhook(t, h, "conformance/new-head", forge.ActionUpdated, labelBug)
	p, err := h.PushPullRequest(t.Context(), o.Number)
	arranged(t, "push to a pull request", err)
	want.HeadSHA, want.NewHead = p.SHA, true
	return p.Delivery, want
}

func webhookLabelAdded(t *testing.T, h Harness) (*http.Request, forge.PullRequestEvent) {
	o, want := openForWebhook(t, h, "conformance/label-added", forge.ActionUpdated, labelBug)
	d, err := h.AddLabel(t.Context(), o.Number, labelPreview, author)
	arranged(t, "add a label", err)
	want.LabelsAdded, want.Labels = []string{labelPreview}, []string{labelBug, labelPreview}
	return d, want
}

func webhookLabelRemoved(t *testing.T, h Harness) (*http.Request, forge.PullRequestEvent) {
	o, want := openForWebhook(t, h, "conformance/label-removed", forge.ActionUpdated, labelBug, labelPreview)
	d, err := h.RemoveLabel(t.Context(), o.Number, labelPreview)
	arranged(t, "remove a label", err)
	want.LabelsRemoved, want.Labels = []string{labelPreview}, []string{labelBug}
	return d, want
}

func webhookClosed(t *testing.T, h Harness) (*http.Request, forge.PullRequestEvent) {
	o, want := openForWebhook(t, h, "conformance/closed", forge.ActionClosed)
	return closePR(t, h, o.Number), want
}

func webhookReopened(t *testing.T, h Harness) (*http.Request, forge.PullRequestEvent) {
	o, want := openForWebhook(t, h, "conformance/reopened", forge.ActionReopened)
	closePR(t, h, o.Number)
	d, err := h.ReopenPullRequest(t.Context(), o.Number)
	arranged(t, "reopen a pull request", err)
	return d, want
}

// checkPullRequestEvent checks that ev is the pull request event want:
// repository paths compared ignoring case, label lists in any order.
func checkPullRequestEvent(t *testing.T, h Harness, ev forge.Event, want forge.PullRequestEvent) {
	t.Helper()
	if ev.Name != forge.EventPullRequest || ev.Kind != forge.KindPullRequest {
		t.Fatalf("event name, kind = %q, %v; want %q, %v",
			ev.Name, ev.Kind, forge.EventPullRequest, forge.KindPullRequest)
	}
	got := ev.PullRequest
	if !sameRepo(got.Repo, h.Repo()) {
		t.Errorf("Repo = %q, want %q", got.Repo, h.Repo())
	}
	if got.Number != want.Number || got.Action != want.Action || got.NewHead != want.NewHead {
		t.Errorf("number, action, new head = %d, %q, %v; want %d, %q, %v",
			got.Number, got.Action, got.NewHead, want.Number, want.Action, want.NewHead)
	}
	if got.HeadRef != want.HeadRef || got.HeadSHA != want.HeadSHA || got.Author != want.Author {
		t.Errorf("head ref, head SHA, author = %q, %q, %q; want %q, %q, %q",
			got.HeadRef, got.HeadSHA, got.Author, want.HeadRef, want.HeadSHA, want.Author)
	}
	if !sameSet(got.Labels, want.Labels) || !sameSet(got.LabelsAdded, want.LabelsAdded) ||
		!sameSet(got.LabelsRemoved, want.LabelsRemoved) {
		t.Errorf("labels, added, removed = %q, %q, %q; want %q, %q, %q",
			got.Labels, got.LabelsAdded, got.LabelsRemoved, want.Labels, want.LabelsAdded, want.LabelsRemoved)
	}
}

// webhookComment checks the event of a new comment on an open pull
// request.
func webhookComment(t *testing.T, h Harness) {
	o := open(t, h, NewPullRequest{HeadRef: "conformance/comment-event", Author: author})
	d, err := h.Comment(t.Context(), o.Number, "commenter", "/preview redeploy")
	arranged(t, "comment on a pull request", err)
	ev := parse(t, h, d)
	if ev.Name != forge.EventComment || ev.Kind != forge.KindComment {
		t.Fatalf("event name, kind = %q, %v; want %q, %v", ev.Name, ev.Kind, forge.EventComment, forge.KindComment)
	}
	got := ev.Comment
	if !sameRepo(got.Repo, h.Repo()) || got.Number != o.Number || got.Body != "/preview redeploy" ||
		got.Commenter != "commenter" || !got.Open {
		t.Errorf("comment = %+v, want %q #%d, body /preview redeploy by commenter, open", got, h.Repo(), o.Number)
	}
}

// webhookPush checks the event of a push to ref, deleting it when deleted.
func webhookPush(t *testing.T, h Harness, ref string, deleted bool) {
	p, err := h.PushRepository(t.Context(), ref, deleted)
	arranged(t, "push to the repository", err)
	ev := parse(t, h, p.Delivery)
	if ev.Name != forge.EventPush || ev.Kind != forge.KindPush {
		t.Fatalf("event name, kind = %q, %v; want %q, %v", ev.Name, ev.Kind, forge.EventPush, forge.KindPush)
	}
	got := ev.Push
	if !sameRepo(got.Repo, h.Repo()) || got.Ref != ref || got.DefaultBranch != h.DefaultBranch() ||
		got.After != p.SHA || got.Deleted != deleted {
		t.Errorf("push = %+v, want %q %s (default branch %q) after %q, deleted %v",
			got, h.Repo(), ref, h.DefaultBranch(), p.SHA, deleted)
	}
}
