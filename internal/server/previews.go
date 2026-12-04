package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/badilhq/badil/internal/api"
	"github.com/badilhq/badil/internal/app"
	"github.com/badilhq/badil/internal/preview"
)

// readFailed logs a failed read of the gitops clone on route and answers 503
// with its error. When ctx is done the client has gone and the read failed
// for that reason: it neither logs nor answers.
func readFailed(ctx context.Context, w http.ResponseWriter, route string, err error) {
	if ctx.Err() != nil {
		return
	}
	slog.Default().ErrorContext(ctx, "read failed", slog.String("route", route), slog.String("err", err.Error()))
	writeJSONError(ctx, w, http.StatusServiceUnavailable, err.Error())
}

// handleListPreviews answers GET /v1/previews with every preview of the
// gitops clone, sorted by slug; for an OIDC caller, only the previews that
// pin a pull request of its repository.
func (s *Server) handleListPreviews(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	views, err := s.app.Previews(ctx)
	if err != nil {
		readFailed(ctx, w, routePattern(r), err)
		return
	}
	c := callerOf(ctx)
	out := api.PreviewList{Previews: make([]api.PreviewJSON, 0, len(views))}
	for _, v := range views {
		if c.oidc() && !s.pinsRepo(v, c.repo) {
			continue
		}
		out.Previews = append(out.Previews, s.previewJSON(v))
	}
	writeJSON(ctx, w, http.StatusOK, out)
}

// handleGetPreview answers GET /v1/previews/{slug} with the preview, or 404;
// 404 also for an OIDC caller when the preview pins no pull request of its
// repository.
func (s *Server) handleGetPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := s.app.Preview(ctx, chi.URLParam(r, "slug"))
	if c := callerOf(ctx); err == nil && c.oidc() && !s.pinsRepo(*v, c.repo) {
		err = app.ErrNoPreview
	}
	switch {
	case errors.Is(err, app.ErrNoPreview):
		writeJSONError(ctx, w, http.StatusNotFound, err.Error())
	case err != nil:
		readFailed(ctx, w, routePattern(r), err)
	default:
		writeJSON(ctx, w, http.StatusOK, s.previewJSON(*v))
	}
}

// pinsRepo reports whether a pinned entry of v pins a pull request of repo:
// its pr-url parses, with the forge's ParsePRURL, to repo, compared ignoring
// case. It is the pinned.pr.repo of the read API.
func (s *Server) pinsRepo(v app.PreviewView, repo string) bool {
	for _, e := range v.Entries() {
		if !e.Pinned() || e.Service.Metadata == nil {
			continue
		}
		if r, _, ok := s.forge.ParsePRURL(e.Service.Metadata.PRURL); ok && strings.EqualFold(r, repo) {
			return true
		}
	}
	return false
}

// routePattern returns the route pattern r matched, as chi records it.
func routePattern(r *http.Request) string {
	return chi.RouteContext(r.Context()).RoutePattern()
}

// previewJSON returns the read API view of v, with its status from memory.
func (s *Server) previewJSON(v app.PreviewView) api.PreviewJSON {
	statuses := s.app.PreviewStatus(v.Slug)
	out := api.PreviewJSON{
		Slug:     v.Slug,
		Services: make([]api.PreviewEntryJSON, 0, len(v.Values.Services)+len(v.Values.Dependencies)),
	}
	if created, ok := preview.FirstCreated(*v.Values); ok {
		out.CreatedAt = created.UTC().Format(time.RFC3339)
	}
	if updated, ok := preview.LastDeploy(*v.Values); ok {
		out.UpdatedAt = updated.UTC().Format(time.RFC3339)
		if s.previewTTL > 0 && !v.Catalog.Kept(v.Slug) {
			out.ExpiresAt = updated.Add(s.previewTTL).UTC().Format(time.RFC3339)
		}
	}
	for _, e := range v.Entries() {
		j := api.PreviewEntryJSON{Name: e.Name, Kind: e.Kind, Branch: e.Branch, URL: e.URL, Status: app.StatusUnknown}
		if e.Pinned() {
			j.Pinned = pinnedJSON(s.forge.ParsePRURL, e.Service)
		}
		if st, ok := statuses[e.Name]; ok {
			j.Status, j.Revision, j.StatusAt = st.Status, st.Revision, st.At.UTC().Format(time.RFC3339)
		}
		out.Services = append(out.Services, j)
	}
	return out
}

// pinnedJSON returns the pin of the pinned entry svc, its PR's repository path
// and number parsed from its pr-url with parse.
func pinnedJSON(parse preview.PRURLParser, svc *preview.ServiceEntry) *api.PinnedJSON {
	p := &api.PinnedJSON{SHA: svc.CommitSha}
	if svc.Metadata == nil {
		return p
	}
	p.Author = svc.Metadata.PRAuthor
	p.PR.URL = svc.Metadata.PRURL
	if repo, number, ok := parse(svc.Metadata.PRURL); ok {
		p.PR.Repo, p.PR.Number = repo, number
	}
	return p
}
