package server_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/badilhq/badil/internal/app"
	forgegithub "github.com/badilhq/badil/internal/forge/github"
	"github.com/badilhq/badil/internal/github"
	"github.com/badilhq/badil/internal/metrics"
	"github.com/badilhq/badil/internal/server"
)

// newMetricsServer is newWebhookServer recording into a fresh *Metrics.
func newMetricsServer(t *testing.T) (*server.Server, *metrics.Metrics) {
	t.Helper()
	ghApp, err := github.NewApp(github.AppConfig{
		AppID:         1,
		PrivateKey:    generateTestKey(t),
		WebhookSecret: testWebhookSecret,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	capture := &server.LogCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prev) })

	m := metrics.New()
	f, err := forgegithub.New(nil, ghApp, testInstallationID, "https://github.com")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := app.New(app.Config{Forge: f, Metrics: m})
	return server.NewServer(a, f, f, "test-deploy-token", server.WithMetrics(m)), m
}

func TestWebhookMetrics(t *testing.T) {
	unsigned := func(event string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("X-Github-Event", event)
		req.Header.Set("X-Hub-Signature-256", "sha256=deadbeef")
		return req
	}
	cases := []struct {
		name string
		req  *http.Request
		want string
	}{
		{
			name: "signed ping",
			req:  signedRequest("ping", []byte(`{"zen":"x"}`)),
			want: `badil_webhook_deliveries_total{event="other",status="200"}`,
		},
		{
			name: "signed installation",
			req:  signedRequest("installation", []byte(`{"action":"created","installation":{"id":123}}`)),
			want: `badil_webhook_deliveries_total{event="other",status="200"}`,
		},
		{
			name: "signed installation_repositories",
			req:  signedRequest("installation_repositories", []byte(`{"action":"added","installation":{"id":123}}`)),
			want: `badil_webhook_deliveries_total{event="other",status="200"}`,
		},
		{
			name: "signed push",
			req:  signedRequest("push", []byte(`{"ref":"refs/heads/x","installation":{"id":123}}`)),
			want: `badil_webhook_deliveries_total{event="push",status="200"}`,
		},
		{
			name: "signed ignored pull_request action",
			req: signedRequest("pull_request", []byte(`{"action":"edited","number":7,"installation":{"id":123},`+
				`"repository":{"full_name":"acme/backend-1"}}`)),
			want: `badil_webhook_deliveries_total{event="pull_request",status="200"}`,
		},
		{
			name: "signed other event",
			req:  signedRequest("discussion", []byte(`{"action":"created","installation":{"id":123}}`)),
			want: `badil_webhook_deliveries_total{event="other",status="200"}`,
		},
		{
			name: "signed issue_comment",
			req: signedRequest("issue_comment", []byte(`{"action":"created","installation":{"id":123},`+
				`"issue":{"number":7,"state":"open"},"comment":{"body":"hello"}}`)),
			want: `badil_webhook_deliveries_total{event="comment",status="200"}`,
		},
		{
			name: "signed unparsable",
			req:  signedRequest("pull_request", []byte(`{not json`)),
			want: `badil_webhook_deliveries_total{event="pull_request",status="200"}`,
		},
		{
			name: "signed foreign installation",
			req:  signedRequest("installation", []byte(`{"action":"created","installation":{"id":999}}`)),
			want: `badil_webhook_deliveries_total{event="other",status="403"}`,
		},
		{
			name: "unsigned with an arbitrary event",
			req:  unsigned("random-123"),
			want: `badil_webhook_deliveries_total{event="unverified",status="401"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, m := newMetricsServer(t)
			srv.Handler().ServeHTTP(httptest.NewRecorder(), tc.req)

			expected := "# HELP badil_webhook_deliveries_total Forge webhook deliveries, by event and HTTP status.\n" +
				"# TYPE badil_webhook_deliveries_total counter\n" +
				tc.want + " 1\n"
			if err := testutil.GatherAndCompare(m.Gatherer(), strings.NewReader(expected),
				"badil_webhook_deliveries_total"); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestServerHasNoMetricsRoute(t *testing.T) {
	srv, _ := newMetricsServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /metrics on the main handler = %d, want 404", rec.Code)
	}
}
