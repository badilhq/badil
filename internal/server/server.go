package server

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/badilhq/badil/internal/app"
	"github.com/badilhq/badil/internal/forge"
)

// Recorder records the webhook deliveries the server answers and the
// verifications of the CI job credentials it gets. *metrics.Metrics
// implements it.
type Recorder interface {
	WebhookDelivery(event, status string)
	// CallerVerification records one verification of a CI job credential:
	// result is ok, invalid or unavailable.
	CallerVerification(result string)
}

// nopRecorder is the Recorder of a Server built without WithMetrics: it
// records nothing.
type nopRecorder struct{}

func (nopRecorder) WebhookDelivery(string, string) {}

func (nopRecorder) CallerVerification(string) {}

// Option configures a Server built by NewServer.
type Option func(*Server)

// WithMetrics records webhook deliveries in m. A nil m leaves the default,
// which records nothing.
func WithMetrics(m Recorder) Option {
	return func(s *Server) {
		if m != nil {
			s.metrics = m
		}
	}
}

// WithStatusToken enables POST /webhooks/status, authenticated by the Bearer
// token; an empty token leaves the route unregistered.
func WithStatusToken(token string) Option {
	return func(s *Server) {
		s.statusToken = token
	}
}

// WithReadToken enables the GET /v1 routes with the Bearer token, besides the
// deploy token. An empty token leaves them to the deploy token alone.
func WithReadToken(token string) Option {
	return func(s *Server) {
		s.readToken = token
	}
}

// WithCallers lets CI jobs call the /v1 routes with a credential c verifies,
// each scoped to its repository, besides the static tokens. A nil c leaves
// the static tokens alone.
func WithCallers(c forge.CallerVerifier) Option {
	return func(s *Server) {
		s.callers = c
	}
}

// WithPreviewTTL sets the TTL of the in-server sweep, which a preview's
// expiresAt adds to its updatedAt; 0, the default, omits expiresAt. A
// preview listed in preview.keep never has one.
func WithPreviewTTL(ttl time.Duration) Option {
	return func(s *Server) {
		s.previewTTL = ttl
	}
}

type Server struct {
	// app runs the reconciles, the deploys, the config syncs and the
	// status intake, and holds the reconcile outcomes and the wake of the
	// waits.
	app   *app.App
	forge forge.Forge
	// webhooks verifies and parses the deliveries of /webhooks/<its name>,
	// nil when the server has no webhook route.
	webhooks    forge.WebhookParser
	metrics     Recorder
	deployToken string
	// statusToken authenticates POST /webhooks/status, "" when it is
	// disabled.
	statusToken string
	// readToken authenticates the GET /v1 routes, besides deployToken.
	readToken string
	// callers verifies the CI jobs' credentials on the /v1 routes, besides
	// the static tokens; nil when there is no caller identity.
	callers forge.CallerVerifier
	// previewTTL is the in-server sweep's TTL, 0 when it does not expire
	// previews.
	previewTTL time.Duration
	// waitTimeout is the longest a wait blocks.
	waitTimeout time.Duration
	// shutdown is closed when the HTTP server's shutdown starts (EndWaits).
	shutdown     chan struct{}
	shutdownOnce sync.Once
	router       chi.Router
}

// NewServer returns the server of the webhooks webhooks parses, on
// POST /webhooks/<webhooks.Name()> (no webhook route when webhooks is nil),
// over the application services a (non-nil) and the forge f, configured by
// opts. The read API is served when deployToken, the read token or the
// caller identity is set, POST /v1/deploy when deployToken is set or the
// caller identity allows deploys, and POST /v1/sync only when deployToken is
// set.
func NewServer(
	a *app.App,
	f forge.Forge,
	webhooks forge.WebhookParser,
	deployToken string,
	opts ...Option,
) *Server {
	s := &Server{
		app:         a,
		forge:       f,
		webhooks:    webhooks,
		metrics:     nopRecorder{},
		deployToken: deployToken,
		waitTimeout: waitTimeout,
		shutdown:    make(chan struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(accessLog)
	r.Get(healthzPath, s.handleHealthz)
	if webhooks != nil {
		r.Post("/webhooks/"+webhooks.Name(), s.handleWebhook)
	}
	if s.statusToken != "" && s.app.HasStatus() {
		r.With(requireBearer(s.statusToken)).Post(statusPath, s.handleStatusEvent)
	}
	if s.readAPI() {
		r.Route("/v1", func(r chi.Router) {
			if s.DeployAPI() {
				r.With(s.resolveBearer(s.tokens(callerDeployToken))).Post("/deploy", s.handleDeploy)
			}
			if deployToken != "" {
				r.With(s.resolveBearer(s.tokens(callerDeployToken))).Post("/sync", s.handleSync)
			}
			r.Group(func(r chi.Router) {
				r.Use(s.resolveBearer(s.tokens(callerReadToken, callerDeployToken)))
				r.Get("/previews", s.handleListPreviews)
				r.Get("/previews/{slug}", s.handleGetPreview)
				r.Get("/previews/{slug}/wait", s.handleSlugWait)
				r.Get("/wait", s.handleWait)
			})
		})
	}
	s.router = r
	return s
}

// readAPI reports whether the GET /v1 routes are served: the deploy token,
// the read token or the caller identity is set.
func (s *Server) readAPI() bool {
	return s.deployToken != "" || s.readToken != "" || s.callers != nil
}

// DeployAPI reports whether POST /v1/deploy is served: the deploy token is
// set, or the caller identity allows deploys.
func (s *Server) DeployAPI() bool {
	return s.deployToken != "" || s.callers != nil && s.callers.DeployAllowed()
}

func (s *Server) Handler() http.Handler {
	return s.router
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// EndWaits ends every blocked wait, which answers its current state at once,
// and every later one after its first evaluation. It is registered with
// http.Server.RegisterOnShutdown, so shutdown does not wait for long polls.
func (s *Server) EndWaits() {
	s.shutdownOnce.Do(func() { close(s.shutdown) })
}
