package lifecycle

import (
	"maps"
	"slices"
	"testing"

	"github.com/badilhq/badil/internal/forge"
	"github.com/badilhq/badil/internal/preview"
)

// setsCase is a pull request event, the PR read afterwards, and what the
// reconcile decides from them: the payload guard's skip reason, or the
// previews the PR leaves and the reason of each.
type setsCase struct {
	name    string
	ev      Event
	open    bool
	labels  []string // the PR's labels, as read
	skip    string
	reasons map[string]string // cleanup slug -> reason
}

// updated is an updated event of acme/front#42 adding added and removing
// removed, whose payload carries labels.
func updated(newHead bool, added, removed []string, labels ...string) Event {
	return Event{
		Target: Target{Repo: "acme/front", Number: 42}, Action: forge.ActionUpdated,
		NewHead: newHead, LabelsAdded: added, LabelsRemoved: removed, Labels: labels,
	}
}

// prEvent is an event of action of acme/front#42 whose payload carries
// labels.
func prEvent(action string, labels ...string) Event {
	return Event{Target: Target{Repo: "acme/front", Number: 42}, Action: action, Labels: labels}
}

// checkSets runs tc: the payload guard, then, when it lets the event
// through, the cleanup slugs and their reasons for the PR on head branch
// feature/pricing.
func checkSets(t *testing.T, tc setsCase) {
	t.Helper()
	const label = "preview"
	skip := ""
	if tc.ev.Action != forge.ActionClosed {
		skip = payloadSkipReason(tc.ev, label)
	}
	if skip != tc.skip {
		t.Fatalf("skip = %q, want %q", skip, tc.skip)
	}
	if skip != "" {
		return
	}
	pr := &forge.PullRequest{Open: tc.open, HeadRef: "feature/pricing", Labels: tc.labels}
	target := preview.ResolveTarget(pr.Labels, pr.HeadRef, label)
	slugs := cleanupSlugs(target, pr, tc.ev, label)
	reason := cleanupReason(target, pr, tc.ev, label)
	got := map[string]string{}
	for _, slug := range slugs {
		got[slug] = reason(slug)
	}
	if want := slices.Sorted(maps.Keys(tc.reasons)); !slices.Equal(slugs, want) {
		t.Errorf("cleanup slugs = %v, want %v", slugs, want)
	}
	if !maps.Equal(got, tc.reasons) {
		t.Errorf("reasons = %v, want %v", got, tc.reasons)
	}
}

// TestReconcileSets_GitHubDeliveries covers each GitHub pull_request action
// as the adapter translates it, with single-label sets: today's guard, slugs
// and reasons, except the reasons of an unlabeled delivery's cleanup slugs
// other than the removed label's.
func TestReconcileSets_GitHubDeliveries(t *testing.T) {
	const branch = "feature-pricing"
	labeled := func(l string, labels ...string) Event { return updated(false, []string{l}, nil, labels...) }
	unlabeled := func(l string, labels ...string) Event { return updated(false, nil, []string{l}, labels...) }
	for _, tc := range []setsCase{
		{name: "opened with the label", ev: prEvent(forge.ActionOpened, "preview"), open: true,
			labels: []string{"preview"}, reasons: map[string]string{}},
		{name: "opened without the label", ev: prEvent(forge.ActionOpened, "bug"), skip: NotLabeledReason},
		{name: "opened with an empty named label", ev: prEvent(forge.ActionOpened, "preview:--"),
			skip: NotLabeledReason},
		{name: "reopened with a named label", ev: prEvent(forge.ActionReopened, "preview:a"), open: true,
			labels: []string{"preview:a"}, reasons: map[string]string{branch: "moved to preview `a`"}},
		{name: "reopened without the label", ev: prEvent(forge.ActionReopened), skip: NotLabeledReason},
		{name: "synchronize with the label", ev: updated(true, nil, nil, "preview"), open: true,
			labels: []string{"preview"}, reasons: map[string]string{}},
		{name: "synchronize without the label", ev: updated(true, nil, nil, "bug"), skip: NotLabeledReason},
		{name: "labeled plain", ev: labeled("preview", "preview"), open: true,
			labels: []string{"preview"}, reasons: map[string]string{}},
		{name: "labeled named over plain", ev: labeled("preview:b", "preview", "preview:b"), open: true,
			labels: []string{"preview", "preview:b"}, reasons: map[string]string{branch: "moved to preview `b`"}},
		{name: "labeled into a conflict", ev: labeled("preview:b", "preview:a", "preview:b"), open: true,
			labels: []string{"preview:a", "preview:b"}, reasons: map[string]string{
				"a": "conflicting `preview:` labels", "b": "conflicting `preview:` labels",
				branch: "conflicting `preview:` labels",
			}},
		{name: "labeled another label", ev: labeled("bug", "bug", "preview"), skip: OtherLabelReason},
		{name: "labeled an empty named label", ev: labeled("preview:", "preview:"), skip: OtherLabelReason},
		{name: "unlabeled plain", ev: unlabeled("preview"), open: true,
			reasons: map[string]string{branch: "label `preview` removed"}},
		{name: "unlabeled named, moved to another", ev: unlabeled("preview:a", "preview:b"), open: true,
			labels: []string{"preview:b"}, reasons: map[string]string{
				"a": "label `preview:a` removed", branch: "moved to preview `b`",
			}},
		{name: "unlabeled named, no target left", ev: unlabeled("preview:a"), open: true,
			reasons: map[string]string{"a": "label `preview:a` removed", branch: "label `preview` removed"}},
		{name: "unlabeled named, conflict left", ev: unlabeled("preview:a", "preview:b", "preview:c"), open: true,
			labels: []string{"preview:b", "preview:c"}, reasons: map[string]string{
				"a": "label `preview:a` removed", "b": "conflicting `preview:` labels",
				"c": "conflicting `preview:` labels", branch: "conflicting `preview:` labels",
			}},
		{name: "unlabeled named, plain left", ev: unlabeled("preview:a", "preview"), open: true,
			labels: []string{"preview"}, reasons: map[string]string{"a": "label `preview:a` removed"}},
		{name: "unlabeled another label", ev: unlabeled("bug", "preview"), skip: OtherLabelReason},
		{name: "unlabeled on a closed PR", ev: unlabeled("preview:a"),
			reasons: map[string]string{"a": PRClosedReason, branch: PRClosedReason}},
		{name: "closed", ev: prEvent(forge.ActionClosed, "preview:a"), labels: []string{"preview:a"},
			reasons: map[string]string{"a": PRClosedReason, branch: PRClosedReason}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkSets(t, tc) })
	}
}

// TestReconcileSets_MultiLabel covers updated events whose label changes
// hold several labels, as a GitLab merge request update does.
func TestReconcileSets_MultiLabel(t *testing.T) {
	const branch = "feature-pricing"
	for _, tc := range []setsCase{
		{name: "two named labels removed", ev: updated(false, nil, []string{"preview:a", "preview:b"}), open: true,
			reasons: map[string]string{
				"a": "label `preview:a` removed", "b": "label `preview:b` removed", branch: "label `preview` removed",
			}},
		{name: "plain and named removed", ev: updated(false, nil, []string{"preview", "preview:a", "bug"}), open: true,
			reasons: map[string]string{"a": "label `preview:a` removed", branch: "label `preview` removed"}},
		{name: "first removed label wins", ev: updated(false, nil, []string{"preview", "preview:feature-pricing"}),
			open: true, reasons: map[string]string{branch: "label `preview` removed"}},
		{name: "first removed label wins, reversed",
			ev: updated(false, nil, []string{"preview:feature-pricing", "preview"}), open: true,
			reasons: map[string]string{branch: "label `preview:feature-pricing` removed"}},
		{name: "named swapped", ev: updated(false, []string{"preview:b"}, []string{"preview:a"}, "preview:b"),
			open: true, labels: []string{"preview:b"},
			reasons: map[string]string{"a": "label `preview:a` removed", branch: "moved to preview `b`"}},
		{name: "another label added, a preview label removed",
			ev: updated(false, []string{"bug"}, []string{"preview:a"}), open: true,
			reasons: map[string]string{"a": "label `preview:a` removed", branch: "label `preview` removed"}},
		{name: "other labels only", ev: updated(false, []string{"bug", "preview:"}, []string{"docs"}, "preview"),
			skip: OtherLabelReason},
		{name: "new head and another label on a labelled PR",
			ev: updated(true, []string{"bug"}, nil, "preview", "bug"), open: true,
			labels: []string{"preview", "bug"}, reasons: map[string]string{}},
		{name: "new head and another label on an unlabelled PR",
			ev: updated(true, []string{"bug"}, []string{"docs"}, "bug"), skip: NotLabeledReason},
		{name: "new head and a preview label removed",
			ev: updated(true, nil, []string{"preview:a"}), open: true,
			reasons: map[string]string{"a": "label `preview:a` removed", branch: "label `preview` removed"}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkSets(t, tc) })
	}
}
