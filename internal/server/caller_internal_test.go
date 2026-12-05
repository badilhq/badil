package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/badilhq/badil/internal/api"
	"github.com/badilhq/badil/internal/app"
	"github.com/badilhq/badil/internal/forge"
	"github.com/badilhq/badil/internal/metrics"
	"github.com/badilhq/badil/internal/status"
)

// fakeCallers is a caller identity: the credential job:<repo> is a job of
// repo run by octocat, down cannot be verified and any other credential is
// rejected. deploy is DeployAllowed.
type fakeCallers struct {
	deploy bool
}

func (*fakeCallers) VerifyCaller(_ context.Context, credential string) (forge.Caller, error) {
	if repo, ok := strings.CutPrefix(credential, "job:"); ok {
		return forge.Caller{Repo: repo, Actor: "octocat"}, nil
	}
	if credential == "down" {
		return forge.Caller{}, fmt.Errorf("%w: issuer down", forge.ErrCallerUnavailable)
	}
	return forge.Caller{}, fmt.Errorf("%w: bad signature", forge.ErrCallerInvalid)
}

func (f *fakeCallers) DeployAllowed() bool { return f.deploy }

// job is the bearer of a job of repo.
func job(repo string) string { return "Bearer job:" + repo }

// callerServer is the configuration of a server of a caller test: its
// tokens, its caller identity (none when nil) and its metrics (none when
// nil).
type callerServer struct {
	deploy, read string
	callers      *fakeCallers
	metrics      *metrics.Metrics
}

// build returns a server over fg configured by c, whose waits answer at
// once.
func (c callerServer) build(t *testing.T, fg *fakeGitops) *Server {
	t.Helper()
	fg.open(t)
	a := app.New(app.Config{Store: fg, Forge: fg, FanOut: fakeFanOut(fg), Status: status.NewMemory()})
	opts := []Option{WithReadToken(c.read)}
	if c.callers != nil {
		opts = append(opts, WithCallers(c.callers))
	}
	if c.metrics != nil {
		opts = append(opts, WithMetrics(c.metrics))
	}
	s := NewServer(a, fg, nil, c.deploy, opts...)
	s.waitTimeout = time.Millisecond
	return s
}

// callerFake is the readFake of readBadil: feature-x pins backend-1 by
// acme/backend-1#42 and bare pins nothing. Its pull request is
// acme/backend-1#42, from a fork when fork is set.
func callerFake(fork bool) *fakeGitops {
	fg := readFake(readBadil, pinnedEntry("backend-1", backend42))
	fg.pr = deployPR("feature/x")
	if fork {
		fg.pr.HeadRepo = "forker/backend-1"
	}
	return fg
}

// captureJSON sends the default logger's records, with their attributes, to
// a buffer as JSON lines, for the length of t.
func captureJSON(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// logLines returns the records of buf whose msg is msg.
func logLines(t *testing.T, buf *bytes.Buffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.Lines(buf.String()) {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

// errorBody returns rec's JSON error, failing t unless rec has code.
func errorBody(t *testing.T, rec interface {
	Result() *http.Response
}, code int,
) string {
	t.Helper()
	resp := rec.Result()
	defer resp.Body.Close()
	var body api.ErrorResponse
	if resp.StatusCode != code {
		t.Fatalf("status = %d, want %d", resp.StatusCode, code)
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	return body.Error
}

// TestCallers_RouteAvailability checks which /v1 routes are served for each
// combination of the tokens and the caller identity: a served route answers
// a request without credentials 401, a route not served 404.
func TestCallers_RouteAvailability(t *testing.T) {
	cases := []struct {
		name                string
		cfg                 callerServer
		reads, deploy, sync bool
	}{
		{name: "nothing", cfg: callerServer{}},
		{name: "read token", cfg: callerServer{read: testReadToken}, reads: true},
		{name: "deploy token", cfg: callerServer{deploy: testDeployToken}, reads: true, deploy: true, sync: true},
		{name: "callers, deploy off", cfg: callerServer{callers: &fakeCallers{}}, reads: true},
		{name: "callers, deploy on", cfg: callerServer{callers: &fakeCallers{deploy: true}}, reads: true, deploy: true},
		{
			name:   "read token and callers, deploy on",
			cfg:    callerServer{read: testReadToken, callers: &fakeCallers{deploy: true}},
			reads:  true,
			deploy: true,
		},
		{
			name:   "deploy token and callers, deploy off",
			cfg:    callerServer{deploy: testDeployToken, callers: &fakeCallers{}},
			reads:  true,
			deploy: true,
			sync:   true,
		},
	}
	served := func(on bool) int {
		if on {
			return http.StatusUnauthorized
		}
		return http.StatusNotFound
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.cfg.build(t, callerFake(false))
			for _, c := range []struct {
				method, path string
				want         int
			}{
				{http.MethodGet, "/v1/previews", served(tc.reads)},
				{http.MethodGet, "/v1/previews/feature-x", served(tc.reads)},
				{http.MethodGet, "/v1/previews/feature-x/wait", served(tc.reads)},
				{http.MethodGet, "/v1/wait?repo=acme/backend-1&pr=42", served(tc.reads)},
				{http.MethodPost, "/v1/deploy", served(tc.deploy)},
				{http.MethodPost, "/v1/sync", served(tc.sync)},
			} {
				if rec := send(s, c.method, c.path, "{}", ""); rec.Code != c.want {
					t.Errorf("%s %s = %d, want %d", c.method, c.path, rec.Code, c.want)
				}
			}
			if got := s.DeployAPI(); got != tc.deploy {
				t.Errorf("DeployAPI() = %v, want %v", got, tc.deploy)
			}
		})
	}
}

// TestCallers_BearerResolution checks the answers, the log lines and the
// metric of each credential when the server has a caller identity.
func TestCallers_BearerResolution(t *testing.T) {
	logs := captureJSON(t)
	m := metrics.New()
	s := callerServer{read: testReadToken, deploy: testDeployToken, callers: &fakeCallers{}, metrics: m}.
		build(t, callerFake(false))

	for _, c := range []struct {
		name, auth string
		want       int
	}{
		{"no header", "", http.StatusUnauthorized},
		{"basic scheme", "Basic job:acme/backend-1", http.StatusUnauthorized},
		{"no credential", "Bearer", http.StatusUnauthorized},
		{"read token", "Bearer " + testReadToken, http.StatusOK},
		{"deploy token", "Bearer " + testDeployToken, http.StatusOK},
		{"verified job", job("acme/backend-1"), http.StatusOK},
		{"verified job, lowercase scheme", "bearer job:acme/backend-1", http.StatusOK},
		{"rejected", "Bearer wrong", http.StatusUnauthorized},
		{"unavailable", "Bearer down", http.StatusServiceUnavailable},
	} {
		if rec := send(s, http.MethodGet, "/v1/previews", "", c.auth); rec.Code != c.want {
			t.Errorf("%s: status = %d %q, want %d", c.name, rec.Code, rec.Body.String(), c.want)
		}
	}
	if got := errorBody(
		t,
		send(s, http.MethodGet, "/v1/previews", "", "Bearer down"),
		http.StatusServiceUnavailable,
	); got !=
		"oidc verification unavailable" {
		t.Errorf("unavailable error = %q", got)
	}
	if rec := send(s, http.MethodGet, "/v1/previews", "", "Bearer wrong"); strings.TrimSpace(rec.Body.String()) !=
		"unauthorized" {
		t.Errorf("rejected body = %q, want unauthorized", rec.Body.String())
	}

	err := testutil.GatherAndCompare(m.Gatherer(), strings.NewReader(`
# HELP badil_caller_verifications_total Verifications of the CI job credentials presented to the API, by result.
# TYPE badil_caller_verifications_total counter
badil_caller_verifications_total{result="invalid"} 2
badil_caller_verifications_total{result="ok"} 2
badil_caller_verifications_total{result="unavailable"} 2
`), "badil_caller_verifications_total")
	if err != nil {
		t.Error(err)
	}

	rejected := logLines(t, logs, "caller rejected")
	if len(rejected) != 2 || rejected[0]["level"] != "WARN" ||
		rejected[0]["err"] != "forge: caller credential rejected: bad signature" {
		t.Errorf("caller rejected lines = %v, want 2 at WARN with the error", rejected)
	}
	failed := logLines(t, logs, "caller verification failed")
	if len(failed) != 2 || failed[0]["level"] != "ERROR" ||
		failed[0]["err"] != "forge: caller verification unavailable: issuer down" {
		t.Errorf("caller verification failed lines = %v, want 2 at ERROR with the error", failed)
	}
}

// TestCallers_StaticTokenWithoutCallers checks that a credential that is no
// static token is 401 without a caller identity, and is not verified.
func TestCallers_StaticTokenWithoutCallers(t *testing.T) {
	m := metrics.New()
	s := callerServer{read: testReadToken, metrics: m}.build(t, callerFake(false))
	if rec := send(s, http.MethodGet, "/v1/previews", "", job("acme/backend-1")); rec.Code != http.StatusUnauthorized {
		t.Errorf("job without callers = %d, want 401", rec.Code)
	}
	if n, err := testutil.GatherAndCount(m.Gatherer(), "badil_caller_verifications_total"); err != nil || n != 0 {
		t.Errorf("caller verifications = %d (err %v), want none", n, err)
	}
}

// TestCallers_RepoWithoutService checks that a job of a repository without a
// service in badil.yaml is refused on every /v1 route, and that a badil.yaml
// that can't be read answers 503.
func TestCallers_RepoWithoutService(t *testing.T) {
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/v1/previews", ""},
		{http.MethodGet, "/v1/previews/feature-x", ""},
		{http.MethodGet, "/v1/previews/feature-x/wait", ""},
		{http.MethodGet, "/v1/wait?repo=acme/other&pr=1", ""},
		{http.MethodPost, "/v1/deploy", validBody()},
		{http.MethodPost, "/v1/sync", "{}"},
	}
	cfg := callerServer{deploy: testDeployToken, callers: &fakeCallers{deploy: true}}
	t.Run("no service", func(t *testing.T) {
		s := cfg.build(t, callerFake(false))
		for _, r := range routes {
			got := errorBody(t, send(s, r.method, r.path, r.body, job("acme/other")), http.StatusForbidden)
			if want := "repository acme/other has no service in badil.yaml"; got != want {
				t.Errorf("%s %s error = %q, want %q", r.method, r.path, got, want)
			}
		}
	})
	t.Run("badil.yaml unreadable", func(t *testing.T) {
		logs := captureJSON(t)
		fg := callerFake(false)
		s := cfg.build(t, fg)
		fg.catalogErr = errors.New("clone unreadable")
		for _, r := range routes {
			if got := errorBody(t, send(s, r.method, r.path, r.body, job("acme/backend-1")),
				http.StatusServiceUnavailable); got != "clone unreadable" {
				t.Errorf("%s %s error = %q, want clone unreadable", r.method, r.path, got)
			}
		}
		if n := len(logLines(t, logs, "read failed")); n != len(routes) {
			t.Errorf("read failed lines = %d, want %d", n, len(routes))
		}
	})
}

// TestCallers_ReadRules checks the read routes for a job: the previews it
// lists and gets, the PRs it waits on, and wait by slug refused.
func TestCallers_ReadRules(t *testing.T) {
	s := callerServer{callers: &fakeCallers{}}.build(t, callerFake(false))
	slugs := func(repo string) []string {
		list := decode[api.PreviewList](t, send(s, http.MethodGet, "/v1/previews", "", job(repo)), http.StatusOK)
		out := []string{}
		for _, p := range list.Previews {
			out = append(out, p.Slug)
		}
		return out
	}
	if got := slugs("acme/backend-1"); strings.Join(got, ",") != "feature-x" {
		t.Errorf("acme/backend-1 lists %v, want [feature-x]", got)
	}
	if got := slugs("ACME/Backend-1"); strings.Join(got, ",") != "feature-x" {
		t.Errorf("ACME/Backend-1 lists %v, want [feature-x]", got)
	}
	if got := slugs("acme/front"); len(got) != 0 {
		t.Errorf("acme/front lists %v, want none", got)
	}

	for _, c := range []struct {
		repo, path string
		want       int
		wantErr    string
	}{
		{"acme/backend-1", "/v1/previews/feature-x", http.StatusOK, ""},
		{"acme/front", "/v1/previews/feature-x", http.StatusNotFound, "preview not found"},
		{"acme/backend-1", "/v1/previews/bare", http.StatusNotFound, "preview not found"},
		{"acme/backend-1", "/v1/previews/missing", http.StatusNotFound, "preview not found"},
		{"acme/backend-1", "/v1/wait?repo=acme/backend-1&pr=42", http.StatusOK, ""},
		{"acme/backend-1", "/v1/wait?repo=ACME/backend-1&pr=42", http.StatusOK, ""},
		{
			"acme/backend-1", "/v1/wait?repo=acme/front&pr=7", http.StatusForbidden,
			"repository acme/backend-1 may not read acme/front",
		},
		{"acme/backend-1", "/v1/wait?repo=acme/front", http.StatusBadRequest, "repo and pr are required"},
		{
			"acme/backend-1", "/v1/previews/feature-x/wait", http.StatusForbidden,
			"wait by slug needs BADIL_READ_TOKEN or BADIL_DEPLOY_TOKEN",
		},
	} {
		rec := send(s, http.MethodGet, c.path, "", job(c.repo))
		if c.wantErr == "" {
			if rec.Code != c.want {
				t.Errorf("%s GET %s = %d %q, want %d", c.repo, c.path, rec.Code, rec.Body.String(), c.want)
			}
			continue
		}
		if got := errorBody(t, rec, c.want); got != c.wantErr {
			t.Errorf("%s GET %s error = %q, want %q", c.repo, c.path, got, c.wantErr)
		}
	}
}

// TestCallers_DeployAndSyncRules checks deploy and sync for a job: deploy
// off, another repository's service, a fork PR, an unknown service and its
// own PR.
func TestCallers_DeployAndSyncRules(t *testing.T) {
	body := func(service string) string {
		return strings.Replace(validBody(), `"backend-1"`, `"`+service+`"`, 1)
	}
	cases := []struct {
		name, repo, body string
		deploy, fork     bool
		want             int
		wantErr          string
	}{
		{
			name: "deploy off", repo: "acme/backend-1", body: validBody(), want: http.StatusForbidden,
			wantErr: "deploy over oidc is off",
		},
		{
			name: "deploy off, bad body", repo: "acme/backend-1", body: "{", want: http.StatusForbidden,
			wantErr: "deploy over oidc is off",
		},
		{
			name: "bad body", repo: "acme/backend-1", body: "{}", deploy: true, want: http.StatusBadRequest,
			wantErr: "missing required field: service",
		},
		{
			name: "other repository's service", repo: "acme/front", body: validBody(), deploy: true,
			want: http.StatusForbidden, wantErr: "repository acme/front may not deploy backend-1",
		},
		{
			name: "fork PR", repo: "acme/backend-1", body: validBody(), deploy: true, fork: true,
			want: http.StatusForbidden, wantErr: "pull request acme/backend-1#42 is from a fork",
		},
		{
			name: "fork PR, other case", repo: "Acme/Backend-1", body: validBody(), deploy: true, fork: true,
			want: http.StatusForbidden, wantErr: "pull request acme/backend-1#42 is from a fork",
		},
		{
			name: "unknown service", repo: "acme/backend-1", body: body("nope"), deploy: true,
			want: http.StatusNotFound, wantErr: `service "nope" not in catalog`,
		},
		{name: "own PR", repo: "acme/backend-1", body: validBody(), deploy: true, want: http.StatusOK},
		{name: "own PR, other case", repo: "Acme/Backend-1", body: validBody(), deploy: true, want: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fg := callerFake(tc.fork)
			s := callerServer{deploy: testDeployToken, callers: &fakeCallers{deploy: tc.deploy}}.build(t, fg)
			rec := send(s, http.MethodPost, "/v1/deploy", tc.body, job(tc.repo))
			if tc.wantErr == "" {
				if rec.Code != tc.want {
					t.Fatalf("status = %d %q, want %d", rec.Code, rec.Body.String(), tc.want)
				}
				if fg.capturedSlug != "feature-x" {
					t.Errorf("deployed slug = %q, want feature-x", fg.capturedSlug)
				}
				return
			}
			if got := errorBody(t, rec, tc.want); got != tc.wantErr {
				t.Errorf("error = %q, want %q", got, tc.wantErr)
			}
			if fg.capturedSlug != "" {
				t.Errorf("deployed %q, want no deploy", fg.capturedSlug)
			}
		})
	}
}

// TestCallers_SyncRefused checks that a job never syncs.
func TestCallers_SyncRefused(t *testing.T) {
	fg := callerFake(false)
	s := callerServer{deploy: testDeployToken, callers: &fakeCallers{deploy: true}}.build(t, fg)
	if got := errorBody(t, send(s, http.MethodPost, "/v1/sync", "{}", job("acme/backend-1")),
		http.StatusForbidden); got != "sync needs BADIL_DEPLOY_TOKEN" {
		t.Errorf("error = %q", got)
	}
	if len(fg.syncs) != 0 {
		t.Errorf("synced %v, want nothing", fg.syncs)
	}
}

// TestCallers_StaticTokensKeepFullAccess checks that the static tokens
// answer every /v1 route as they do without a caller identity.
func TestCallers_StaticTokensKeepFullAccess(t *testing.T) {
	calls := []struct{ method, path, body, token string }{
		{http.MethodGet, "/v1/previews", "", testReadToken},
		{http.MethodGet, "/v1/previews/feature-x", "", testReadToken},
		{http.MethodGet, "/v1/previews/feature-x/wait", "", testReadToken},
		{http.MethodGet, "/v1/wait?repo=acme/front&pr=7", "", testReadToken},
		{http.MethodGet, "/v1/previews", "", testDeployToken},
		{http.MethodGet, "/v1/previews/feature-x/wait", "", testDeployToken},
		{http.MethodGet, "/v1/wait?repo=acme/front&pr=7", "", testDeployToken},
		{http.MethodPost, "/v1/deploy", "", testReadToken},
		{http.MethodPost, "/v1/sync", "{}", testReadToken},
		{http.MethodPost, "/v1/sync", "{}", testDeployToken},
		{http.MethodPost, "/v1/deploy", validBody(), testDeployToken},
	}
	answers := func(t *testing.T, callers *fakeCallers) []int {
		t.Helper()
		var out []int
		for _, c := range calls {
			s := callerServer{read: testReadToken, deploy: testDeployToken, callers: callers}.build(t, callerFake(true))
			out = append(out, send(s, c.method, c.path, c.body, "Bearer "+c.token).Code)
		}
		return out
	}
	without := answers(t, nil)
	with := answers(t, &fakeCallers{deploy: true})
	for i, c := range calls {
		if with[i] != without[i] {
			t.Errorf("%s %s with %s = %d with callers, %d without", c.method, c.path, c.token, with[i], without[i])
		}
	}
	if want := []int{200, 200, 200, 200, 200, 200, 200, 401, 401, 200, 200}; fmt.Sprint(with) != fmt.Sprint(want) {
		t.Errorf("answers = %v, want %v", with, want)
	}
}

// TestCallers_LogFields checks the caller fields of the http request line and
// of the deploy lines.
func TestCallers_LogFields(t *testing.T) {
	logs := captureJSON(t)
	fg := callerFake(false)
	s := callerServer{read: testReadToken, deploy: testDeployToken, callers: &fakeCallers{deploy: true}}.build(t, fg)
	send(s, http.MethodGet, "/v1/previews", "", "")
	send(s, http.MethodGet, "/v1/previews", "", "Bearer "+testReadToken)
	send(s, http.MethodGet, "/v1/previews", "", "Bearer "+testDeployToken)
	send(s, http.MethodGet, "/v1/previews", "", job("acme/backend-1"))
	send(s, http.MethodPost, "/v1/deploy", validBody(), job("acme/backend-1"))

	type fields struct{ caller, repo, actor any }
	of := func(rec map[string]any) fields { return fields{rec["caller"], rec["repo"], rec["actor"]} }
	oidc := fields{"oidc", "acme/backend-1", "octocat"}
	requests := logLines(t, logs, "http request")
	want := []fields{{}, {caller: "read-token"}, {caller: "deploy-token"}, oidc, oidc}
	if len(requests) != len(want) {
		t.Fatalf("http request lines = %d, want %d", len(requests), len(want))
	}
	for i, rec := range requests {
		if of(rec) != want[i] {
			t.Errorf("http request %d fields = %+v, want %+v", i, of(rec), want[i])
		}
	}
	succeeded := logLines(t, logs, "deploy succeeded")
	if len(succeeded) != 1 || of(succeeded[0]) != oidc {
		t.Errorf("deploy succeeded lines = %v, want one with %+v", succeeded, oidc)
	}

	fg.fanOutErr = errors.New("comment failed")
	fg.applyErr = nil
	send(s, http.MethodPost, "/v1/deploy", validBody(), "Bearer "+testDeployToken)
	if fanOut := logLines(t, logs, "comment fan-out had failures"); len(fanOut) != 1 ||
		of(fanOut[0]) != (fields{caller: "deploy-token"}) {
		t.Errorf("comment fan-out lines = %v, want one with caller deploy-token", fanOut)
	}
	fg.applyErr = errors.New("push failed")
	send(s, http.MethodPost, "/v1/deploy", validBody(), job("acme/backend-1"))
	if failed := logLines(t, logs, "deploy failed"); len(failed) != 1 || of(failed[0]) != oidc {
		t.Errorf("deploy failed lines = %v, want one with %+v", failed, oidc)
	}
}
