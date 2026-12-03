package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/app"
	"github.com/badilhq/badil/internal/forge"
)

// namedParser is a forge.WebhookParser named name whose deliveries are all
// forge.KindOther.
type namedParser struct {
	name string
}

func (p namedParser) Name() string { return p.name }

func (namedParser) ParseWebhook(*http.Request) (forge.Event, error) {
	return forge.Event{Name: forge.EventOther}, nil
}

// TestWebhookRoute checks the webhook route is /webhooks/<parser name>, and
// that a server without a parser has none.
func TestWebhookRoute(t *testing.T) {
	post := func(s *Server, path string) int {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}")))
		return rec.Code
	}
	a := app.New(app.Config{})
	named := NewServer(a, nil, namedParser{name: "acme"}, "")
	if got := post(named, "/webhooks/acme"); got != http.StatusOK {
		t.Errorf("POST /webhooks/acme = %d, want %d", got, http.StatusOK)
	}
	if got := post(named, "/webhooks/github"); got != http.StatusNotFound {
		t.Errorf("POST /webhooks/github on a parser named acme = %d, want %d", got, http.StatusNotFound)
	}
	if got := post(NewServer(a, nil, nil, ""), "/webhooks/github"); got != http.StatusNotFound {
		t.Errorf("POST /webhooks/github without a parser = %d, want %d", got, http.StatusNotFound)
	}
}
