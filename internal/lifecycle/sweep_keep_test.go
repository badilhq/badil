package lifecycle_test

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/metrics"
	"github.com/badilhq/badil/internal/preview"
)

// malformedBadil is a badil.yaml that exists but can't be parsed.
const malformedBadil = "services: [\n"

// TestSweep_KeptPreviewsSkipRulesOneAndTwo checks that rules 1 and 2 skip
// the previews listed in preview.keep: feature-x, with no pin, is kept and
// synced; staging, whose only pin is past the TTL, is kept; other, with no
// pin and not listed, is deleted.
func TestSweep_KeptPreviewsSkipRulesOneAndTwo(t *testing.T) {
	capture := captureLogs(t)
	f := &fakeAPI{
		previews: map[string]*preview.Values{
			"staging": values(pin("backend-1", pr42, stale)),
			"other":   values(preview.ServiceEntry{Name: "backend-1"}),
		},
		raw: map[string]string{
			"badil.yaml": sweepBadil + "preview:\n  keep: [feature-x, staging]\n",
			// Not projected on the catalog: step 4 rewrites it.
			"previews/feature-x/values.yaml": marshal(t, *values(preview.ServiceEntry{Name: "backend-1"})),
		},
		prOpen:    map[string]bool{"acme/backend-1#42": true},
		prHeadRef: map[string]string{"acme/backend-1#42": "staging"},
	}
	if err := f.sweep(t, ttl); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	f.assertOneCommit(t, "chore(preview): sweep: delete 1, unpin 0, sync 1", "feature-x: sync", "other: delete")
	if vals := f.g.file("feature-x"); vals == nil || vals.APIVersion != preview.APIVersion || len(vals.Services) != 4 {
		t.Errorf("feature-x = %+v, want it synced on badil.yaml", vals)
	}
	if pins := f.g.pins("staging"); pins["backend-1"] != "abc123" {
		t.Errorf("staging pins = %v, want backend-1 still pinned", pins)
	}
	deleted := capture.find(slog.LevelInfo, "preview deleted")
	if len(deleted) != 1 || deleted[0]["slug"].String() != "other" {
		t.Errorf("preview deleted logs = %v, want other only", deleted)
	}
	// The only fan-out is feature-x's sync summary: staging is not expired.
	if len(f.fanOuts) != 1 || !strings.HasPrefix(f.fanOuts[0].body, "## 🚀 Preview: `feature-x`") ||
		len(f.upserts) != 0 {
		t.Errorf("fanOuts = %+v, upserts = %v; want feature-x's sync summary only", f.fanOuts, f.upserts)
	}
}

// TestSweep_UnparseableCatalogSkipsRulesOneAndTwo checks that a badil.yaml
// that exists but can't be parsed keeps every preview from rules 1 and 2 that
// pass.
func TestSweep_UnparseableCatalogSkipsRulesOneAndTwo(t *testing.T) {
	capture := captureLogs(t)
	f := &fakeAPI{
		previews: map[string]*preview.Values{
			"unpinned": values(preview.ServiceEntry{Name: "backend-1"}),
			"expired":  values(pin("backend-1", pr42, stale)),
		},
		raw:       map[string]string{"badil.yaml": malformedBadil},
		prOpen:    map[string]bool{"acme/backend-1#42": true},
		prHeadRef: map[string]string{"acme/backend-1#42": "expired"},
	}
	if err := f.sweep(t, ttl); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if got := f.g.subjects(); len(got) != 0 {
		t.Errorf("pushed = %q, want nothing", got)
	}
	for _, slug := range []string{"unpinned", "expired"} {
		if f.g.file(slug) == nil {
			t.Errorf("%s deleted, want it kept", slug)
		}
	}
	if logs := capture.find(slog.LevelWarn, "cleanup catalog unavailable"); len(logs) != 1 {
		t.Errorf("cleanup catalog unavailable logs = %v, want one", logs)
	}
	if len(f.fanOuts) != 0 {
		t.Errorf("fanOuts = %+v, want no expiry comment", f.fanOuts)
	}
}

// TestSweep_UnparseableCatalogFailsLastPinTeardown checks that, with a
// badil.yaml that can't be parsed, rule 3's teardown of a closed PR's last
// pin fails instead of deleting the preview: it is recorded as a sweep
// teardown error and logged.
func TestSweep_UnparseableCatalogFailsLastPinTeardown(t *testing.T) {
	capture := captureLogs(t)
	f := &fakeAPI{
		previews: map[string]*preview.Values{"feature-x": values(pin("backend-1", pr42, recent))},
		raw:      map[string]string{"badil.yaml": malformedBadil},
		prOpen:   map[string]bool{},
	}
	f.Metrics = metrics.New()
	if err := f.sweep(t, ttl); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if got := f.g.subjects(); len(got) != 0 {
		t.Errorf("pushed = %q, want no delete", got)
	}
	if pins := f.g.pins("feature-x"); pins["backend-1"] != "abc123" {
		t.Errorf("feature-x pins = %v, want the file still there, backend-1 pinned", pins)
	}
	failed := capture.find(slog.LevelError, "preview teardown failed")
	const want = "teardown previews/feature-x/values.yaml: badil.yaml: "
	if len(failed) != 1 || failed[0]["slug"].String() != "feature-x" ||
		!strings.HasPrefix(failed[0]["err"].String(), want) {
		t.Errorf("preview teardown failed logs = %v, want one for feature-x with prefix %q", failed, want)
	}
	if len(f.upserts) != 0 {
		t.Errorf("upserts = %v, want no comment", f.upserts)
	}
	assertMetrics(t, f.Metrics, map[string]float64{
		`badil_teardowns_total{result="error",trigger="sweep"}`: 1,
	}, "badil_teardowns_total", "badil_sweep_previews_deleted_total")
}
