package lifecycle_test

import (
	"context"
	"log/slog"
	"slices"
	"testing"

	"github.com/badilhq/badil/internal/lifecycle"
	"github.com/badilhq/badil/internal/metrics"
)

// oldUpdatedAt is the updated-at an already-deployed preview is given, so a
// write is seen in its file.
const oldUpdatedAt = "2020-01-01T00:00:00Z"

// redeployEvent is the forced reconcile of acme/<repo>#42 a /preview
// redeploy command queues.
func redeployEvent(repo string) lifecycle.Event {
	return lifecycle.Event{
		Target: lifecycle.Target{Owner: "acme", Repo: repo, FullName: "acme/" + repo, Number: 42},
		Action: "redeploy",
		Force:  true,
	}
}

// deployedAtOld deploys acme/front#42 to feature-pricing at its head SHA,
// then sets its front entry's updated-at to oldUpdatedAt, and returns a fresh
// log capture.
func deployedAtOld(t *testing.T, f *reconcileFake) *logCapture {
	t.Helper()
	capture := deployFirst(t, f, event("labeled", "front", "preview", "preview"))
	vals := *f.g.file("feature-pricing")
	for i := range vals.Services {
		if vals.Services[i].Name == "front" {
			vals.Services[i].Metadata.UpdatedAt = oldUpdatedAt
		}
	}
	f.setPreview(t, "feature-pricing", vals)
	return capture
}

// frontUpdatedAt returns the updated-at of the front entry of
// feature-pricing on f's remote.
func frontUpdatedAt(t *testing.T, f *reconcileFake) string {
	t.Helper()
	for _, s := range f.g.file("feature-pricing").Services {
		if s.Name == "front" && s.Metadata != nil {
			return s.Metadata.UpdatedAt
		}
	}
	t.Fatal("feature-pricing has no front entry with metadata")
	return ""
}

func TestReconcile_ForcedWritesUnchanged(t *testing.T) {
	f := &reconcileFake{pr: fetchedPR("front", true, "preview")}
	capture := deployedAtOld(t, f)
	expiry := newMapExpiry()
	_ = expiry.Mark(context.Background(), "acme/front#42", front42, "old", now)
	api := f.api(t)
	api.Expiry = expiry
	before := len(f.g.pushed())
	res := lifecycle.ReconcilePR(context.Background(), api, redeployEvent("front"))

	if res.Outcome != lifecycle.OutcomeDeployed {
		t.Errorf("result = %+v, want deployed", res)
	}
	if len(f.g.pushed()) != before+1 {
		t.Errorf("pushed = %q, want one new commit", f.g.subjects())
	}
	if got := frontUpdatedAt(t, f); got == oldUpdatedAt {
		t.Errorf("updated-at = %q, want a new one", got)
	}
	if got := deployedLogged(capture); !slices.Equal(got, []string{"feature-pricing/front"}) {
		t.Errorf("deployed = %v, want feature-pricing/front", got)
	}
	if len(f.fanOuts) != 1 {
		t.Errorf("fanOuts = %d, want one", len(f.fanOuts))
	}
	if _, ok := expiry.record("acme/front#42"); ok {
		t.Error("a forced reconcile kept the expiry record")
	}
	assertMetrics(t, f.Metrics, map[string]float64{
		`badil_reconciles_total{outcome="deployed"}`: 1,
	}, "badil_reconciles_total", "badil_reconcile_skips_total")
}

func TestReconcile_UnforcedSkipsUnchanged(t *testing.T) {
	f := &reconcileFake{pr: fetchedPR("front", true, "preview")}
	capture := deployedAtOld(t, f)
	before := len(f.g.pushed())
	ev := redeployEvent("front")
	ev.Force = false
	res := lifecycle.ReconcilePR(context.Background(), f.api(t), ev)

	if res.Outcome != lifecycle.OutcomeSkipped || res.Reason != "already deployed" {
		t.Errorf("result = %+v, want skipped already deployed", res)
	}
	if len(f.g.pushed()) != before || len(f.fanOuts) != 0 {
		t.Errorf("pushed = %q, fanOuts = %v; want nothing new", f.g.subjects(), f.fanOuts)
	}
	if got := frontUpdatedAt(t, f); got != oldUpdatedAt {
		t.Errorf("updated-at = %q, want %q", got, oldUpdatedAt)
	}
	if logs := capture.find(slog.LevelInfo, "preview reconcile skipped"); len(logs) != 1 ||
		logs[0]["reason"].String() != "already deployed" {
		t.Errorf("skip logs = %v, want already deployed", logs)
	}
}

func TestReconcile_ForcedLabellerRefused(t *testing.T) {
	capture := captureLogs(t)
	f := &reconcileFake{
		Metrics:     metrics.New(),
		pr:          fetchedPR("front", true, "preview:pricing"),
		labelEvents: []labelEvent{{"triager", "preview:pricing"}},
		noWrite:     noWriteLogins(),
	}
	res := lifecycle.ReconcilePR(context.Background(), f.api(t), redeployEvent("front"))

	assertLabellerRefused(t, f, capture, res, "triager", labellerBody("pricing", "triager", "preview:pricing"))
	f.assertNothingPushed(t)
}
