// Package metrics holds badil's Prometheus collectors in their own
// registry. A nil *Metrics records nothing, so callers that run without
// metrics pass nil.
package metrics

import (
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	namespace = "badil"

	outcomeSkipped = "skipped"
	resultDeleted  = "deleted"
	resultOK       = "ok"
	resultError    = "error"

	labelResult = "result"
)

// Metrics holds every badil collector and the registry serving them.
type Metrics struct {
	registry *prometheus.Registry

	webhookDeliveries   *prometheus.CounterVec
	callerVerifications *prometheus.CounterVec
	reconciles          *prometheus.CounterVec
	reconcileSkips      *prometheus.CounterVec
	prCommands          *prometheus.CounterVec
	teardowns           *prometheus.CounterVec
	gitopsDuration      *prometheus.HistogramVec
	pushConflicts       *prometheus.CounterVec
	sweepRuns           *prometheus.CounterVec
	sweepLastSuccess    prometheus.Gauge
	sweepDeleted        *prometheus.CounterVec
	previewsSynced      prometheus.Counter
	previews            prometheus.Gauge
	spinUp              *prometheus.HistogramVec
	statusEvents        *prometheus.CounterVec
	catchUpReconciles   prometheus.Counter

	// previewsMu guards previewsN, the value of previews, which never goes
	// below 0.
	previewsMu sync.Mutex
	previewsN  int
}

// New builds a registry holding the Go and process collectors and every
// badil collector.
func New() *Metrics { //nolint:funlen // one literal per collector
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		webhookDeliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "webhook_deliveries_total",
			Help:      "Forge webhook deliveries, by event and HTTP status.",
		}, []string{"event", "status"}),
		callerVerifications: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "caller_verifications_total",
			Help:      "Verifications of the CI job credentials presented to the API, by result.",
		}, []string{labelResult}),
		reconciles: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "reconciles_total",
			Help:      "Pull request reconciles, by outcome.",
		}, []string{"outcome"}),
		reconcileSkips: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "reconcile_skips_total",
			Help:      "Skipped pull request reconciles, by reason.",
		}, []string{"reason"}),
		prCommands: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "pr_commands_total",
			Help:      "Pull request comment commands, by command and result.",
		}, []string{"command", labelResult}),
		teardowns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "teardowns_total",
			Help:      "Preview teardowns of a pull request, by trigger and result.",
		}, []string{"trigger", labelResult}),
		gitopsDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "gitops_operation_duration_seconds",
			Help:      "Duration of gitops repo operations (deploy, teardown, sweep, sync), push retries included, and of the gitops clone's git clone, ls-remote and fetch.",
			Buckets:   prometheus.DefBuckets,
		}, []string{"op", labelResult}),
		pushConflicts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "gitops_push_conflicts_total",
			Help:      "Gitops repo pushes rejected because the remote head moved, by operation.",
		}, []string{"op"}),
		sweepRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "sweep_runs_total",
			Help:      "In-server cleanup sweep runs, by result.",
		}, []string{labelResult}),
		sweepLastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "sweep_last_success_timestamp_seconds",
			Help:      "Unix time of the last successful in-server cleanup sweep, 0 before the first one.",
		}),
		sweepDeleted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "sweep_previews_deleted_total",
			Help:      "Previews deleted by the cleanup sweep, by rule.",
		}, []string{"rule"}),
		previewsSynced: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "previews_synced_total",
			Help:      "Previews rewritten to match badil.yaml, by a sweep, a push or /v1/sync.",
		}),
		previews: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Name:      "previews",
			Help: "Previews in the gitops repo: listed at startup, counted on each create and delete by this server, " +
				"and reset by each in-server cleanup sweep.",
		}),
		spinUp: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "preview_spinup_seconds",
			Help:      "Time from badil's gitops write to the service's Argo CD Application being synced and Healthy.",
			Buckets:   []float64{15, 30, 60, 120, 180, 300, 600, 900, 1800},
		}, []string{"catalog_service"}),
		statusEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "status_events_total",
			Help:      "Renderer status events, by reported status and by whether they were recorded, ignored or failed.",
		}, []string{"status", labelResult}),
		catchUpReconciles: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "catchup_reconciles_total",
			Help:      "Pull request reconciles started by catch-up.",
		}),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.webhookDeliveries,
		m.callerVerifications,
		m.reconciles,
		m.reconcileSkips,
		m.prCommands,
		m.teardowns,
		m.gitopsDuration,
		m.pushConflicts,
		m.sweepRuns,
		m.sweepLastSuccess,
		m.sweepDeleted,
		m.previewsSynced,
		m.previews,
		m.spinUp,
		m.statusEvents,
		m.catchUpReconciles,
	)
	return m
}

// Handler serves the registry in the Prometheus exposition format. A nil
// *Metrics serves 404.
func (m *Metrics) Handler() http.Handler {
	if m == nil {
		return http.NotFoundHandler()
	}
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Gatherer returns the registry holding every collector. A nil *Metrics
// returns a Gatherer with no metrics.
func (m *Metrics) Gatherer() prometheus.Gatherer {
	if m == nil {
		return prometheus.Gatherers{}
	}
	return m.registry
}

// Reconcile counts one reconcile with outcome and, when it was skipped, its
// reason.
func (m *Metrics) Reconcile(outcome, reason string) {
	if m == nil {
		return
	}
	m.reconciles.WithLabelValues(outcome).Inc()
	if outcome == outcomeSkipped {
		m.reconcileSkips.WithLabelValues(reason).Inc()
	}
}

// PRCommand counts one pull request comment command, with result queued,
// refused, ignored or failed.
func (m *Metrics) PRCommand(command, result string) {
	if m == nil {
		return
	}
	m.prCommands.WithLabelValues(command, result).Inc()
}

// Teardown counts one teardown. A teardown that deleted its preview, whatever
// its trigger, also decrements the previews gauge.
func (m *Metrics) Teardown(trigger, result string) {
	if m == nil {
		return
	}
	m.teardowns.WithLabelValues(trigger, result).Inc()
	if result == resultDeleted {
		m.updatePreviews(func(n int) int { return n - 1 })
	}
}

// PreviewsListed sets the previews gauge to the n previews listed in the
// gitops repo.
func (m *Metrics) PreviewsListed(n int) {
	if m == nil {
		return
	}
	m.updatePreviews(func(int) int { return n })
}

// PreviewCreated increments the previews gauge for a preview a deploy
// created.
func (m *Metrics) PreviewCreated() {
	if m == nil {
		return
	}
	m.updatePreviews(func(n int) int { return n + 1 })
}

// SweepListed sets the previews gauge to the n previews a sweep listed.
func (m *Metrics) SweepListed(n int) {
	m.PreviewsListed(n)
}

// SweepDeleted counts one preview deleted by the sweep's rule and decrements
// the previews gauge.
func (m *Metrics) SweepDeleted(rule string) {
	if m == nil {
		return
	}
	m.sweepDeleted.WithLabelValues(rule).Inc()
	m.updatePreviews(func(n int) int { return n - 1 })
}

// PreviewSynced counts one preview rewritten to match badil.yaml, by a sweep,
// a push or /v1/sync.
func (m *Metrics) PreviewSynced() {
	if m == nil {
		return
	}
	m.previewsSynced.Inc()
}

// updatePreviews sets the previews gauge to f of its value, or to 0 when f
// returns less.
func (m *Metrics) updatePreviews(f func(int) int) {
	m.previewsMu.Lock()
	defer m.previewsMu.Unlock()
	m.previewsN = max(f(m.previewsN), 0)
	m.previews.Set(float64(m.previewsN))
}

// WebhookDelivery counts one webhook delivery answered with status.
func (m *Metrics) WebhookDelivery(event, status string) {
	if m == nil {
		return
	}
	m.webhookDeliveries.WithLabelValues(event, status).Inc()
}

// CallerVerification counts one verification of a CI job credential, with
// result ok, invalid or unavailable.
func (m *Metrics) CallerVerification(result string) {
	if m == nil {
		return
	}
	m.callerVerifications.WithLabelValues(result).Inc()
}

// GitopsOp observes the duration d of the gitops operation op, which ended
// with result.
func (m *Metrics) GitopsOp(op, result string, d time.Duration) {
	if m == nil {
		return
	}
	m.gitopsDuration.WithLabelValues(op, result).Observe(d.Seconds())
}

// PushConflict counts one push of the gitops operation op rejected because
// the remote head moved.
func (m *Metrics) PushConflict(op string) {
	if m == nil {
		return
	}
	m.pushConflicts.WithLabelValues(op).Inc()
}

// SweepRun counts one in-server sweep run and, when ok, sets the last success
// timestamp to at.
func (m *Metrics) SweepRun(ok bool, at time.Time) {
	if m == nil {
		return
	}
	if !ok {
		m.sweepRuns.WithLabelValues(resultError).Inc()
		return
	}
	m.sweepRuns.WithLabelValues(resultOK).Inc()
	m.sweepLastSuccess.Set(float64(at.Unix()))
}

// SpinUp observes the spin-up duration d of service.
func (m *Metrics) SpinUp(service string, d time.Duration) {
	if m == nil {
		return
	}
	m.spinUp.WithLabelValues(service).Observe(d.Seconds())
}

// StatusEvent counts one renderer status event reporting status, with
// result recorded, ignored or error.
func (m *Metrics) StatusEvent(status, result string) {
	if m == nil {
		return
	}
	m.statusEvents.WithLabelValues(status, result).Inc()
}

// CatchUpReconcile counts one reconcile started by catch-up.
func (m *Metrics) CatchUpReconcile() {
	if m == nil {
		return
	}
	m.catchUpReconciles.Inc()
}
