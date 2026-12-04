package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/badilhq/badil/internal/forge"
)

// Kinds of the caller of a /v1 request, its caller field in the logs.
const (
	callerReadToken   = "read-token"
	callerDeployToken = "deploy-token"
	callerOIDC        = "oidc"
)

// Results of a caller verification, the result label of
// badil_caller_verifications_total.
const (
	verificationOK          = "ok"
	verificationInvalid     = "invalid"
	verificationUnavailable = "unavailable"
)

// caller is who a /v1 request was resolved to: kind, "" when none was
// resolved, and, for callerOIDC, the job's repository and actor.
type caller struct {
	kind  string
	repo  string
	actor string
}

// oidc reports whether c is a CI job verified by the caller identity.
func (c *caller) oidc() bool {
	return c != nil && c.kind == callerOIDC
}

// attrs returns the log fields of c: caller, and repo and actor for
// callerOIDC; none when no caller was resolved.
func (c *caller) attrs() []any {
	if c == nil || c.kind == "" {
		return nil
	}
	if c.kind != callerOIDC {
		return []any{slog.String("caller", c.kind)}
	}
	return []any{slog.String("caller", c.kind), slog.String("repo", c.repo), slog.String("actor", c.actor)}
}

// callerKey is the request context key of the request's *caller.
type callerKey struct{}

// withCaller returns ctx holding c, the record bearer resolution fills.
func withCaller(ctx context.Context, c *caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// callerOf returns the caller record of ctx, nil when it has none.
func callerOf(ctx context.Context) *caller {
	c, _ := ctx.Value(callerKey{}).(*caller)
	return c
}

// staticToken is a static bearer token a route accepts and the caller kind
// it resolves to.
type staticToken struct {
	value []byte
	kind  string
}

// tokens returns the static tokens of kinds a route accepts, leaving out the
// unset ones: callerReadToken is the read token and callerDeployToken the
// deploy token.
func (s *Server) tokens(kinds ...string) []staticToken {
	var out []staticToken
	for _, kind := range kinds {
		value := s.readToken
		if kind == callerDeployToken {
			value = s.deployToken
		}
		if value != "" {
			out = append(out, staticToken{value: []byte(value), kind: kind})
		}
	}
	return out
}

// resolveBearer returns middleware that resolves the caller of a /v1 route
// from its Bearer credential, the scheme matched case-insensitively. A
// credential equal to one of tokens (compared in constant time) is that
// token's caller. Any other credential is verified by the caller identity,
// when the server has one: a credential it rejects answers 401, a
// verification that could not run 503, and a verified job is a callerOIDC
// caller, let through only when a service of badil.yaml is on its
// repository (403 otherwise, 503 when badil.yaml can't be read). A request
// without a Bearer credential answers 401. The caller is recorded in the
// request's caller record.
func (s *Server) resolveBearer(tokens []staticToken) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			record := callerOf(ctx)
			if record == nil {
				record = &caller{}
				r = r.WithContext(withCaller(ctx, record))
				ctx = r.Context()
			}
			// The auth scheme is a case-insensitive token (RFC 9110 §11.1).
			scheme, credential, ok := strings.Cut(r.Header.Get("Authorization"), " ")
			if !ok || !strings.EqualFold(scheme, "Bearer") {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if kind := matchToken([]byte(credential), tokens); kind != "" {
				record.kind = kind
				next.ServeHTTP(w, r)
				return
			}
			if s.callers == nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			job, ok := s.verifyCaller(ctx, w, credential)
			if !ok {
				return
			}
			record.kind, record.repo, record.actor = callerOIDC, job.Repo, job.Actor
			if !s.callerHasService(w, r, job.Repo) {
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// matchToken returns the kind of the token of tokens that got equals, ""
// when none does, comparing got with each in constant time.
func matchToken(got []byte, tokens []staticToken) string {
	kind := ""
	for _, t := range tokens {
		if subtle.ConstantTimeCompare(got, t.value) == 1 {
			kind = t.kind
		}
	}
	return kind
}

// verifyCaller verifies credential with the caller identity and records the
// verification's result. A rejected credential answers 401, logged as
// caller rejected; a verification that could not run answers 503, logged as
// caller verification failed. ok is false when it answered.
func (s *Server) verifyCaller(
	ctx context.Context, w http.ResponseWriter, credential string,
) (forge.Caller, bool) {
	job, err := s.callers.VerifyCaller(ctx, credential)
	switch {
	case err == nil:
		s.metrics.CallerVerification(verificationOK)
		return job, true
	case errors.Is(err, forge.ErrCallerUnavailable):
		s.metrics.CallerVerification(verificationUnavailable)
		slog.Default().ErrorContext(ctx, "caller verification failed", slog.String("err", err.Error()))
		writeJSONError(ctx, w, http.StatusServiceUnavailable, "oidc verification unavailable")
	default:
		s.metrics.CallerVerification(verificationInvalid)
		slog.Default().WarnContext(ctx, "caller rejected", slog.String("err", err.Error()))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}
	return forge.Caller{}, false
}

// callerHasService reports whether a service of badil.yaml is on repo, the
// repository of an OIDC caller. Otherwise it answers 403, or 503 through
// readFailed when badil.yaml can't be read, and reports false.
func (s *Server) callerHasService(w http.ResponseWriter, r *http.Request, repo string) bool {
	ctx := r.Context()
	has, err := s.app.RepoHasService(ctx, repo)
	switch {
	case err != nil:
		readFailed(ctx, w, routePattern(r), err)
		return false
	case !has:
		writeJSONError(ctx, w, http.StatusForbidden, fmt.Sprintf("repository %s has no service in badil.yaml", repo))
		return false
	}
	return true
}
