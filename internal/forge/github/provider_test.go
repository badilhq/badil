package github_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/badilhq/badil/internal/forge/github"
)

// TestProvider checks the GitHub forge's name and default git username, and
// that NewFromSettings calls no API.
func TestProvider(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	f, err := github.NewFromSettings(mockSettings(t, srv, "https://github.com", 1))
	if err != nil {
		t.Fatalf("NewFromSettings: %v", err)
	}
	if got := f.Name(); got != "github" {
		t.Errorf("Name() = %q, want github", got)
	}
	if got := f.GitUsername(); got != "x-access-token" {
		t.Errorf("GitUsername() = %q, want x-access-token", got)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("NewFromSettings made %d API calls, want none", n)
	}
}

// TestNewFromSettings_InvalidKey checks that a private key that is not a PEM
// key fails as creating the App.
func TestNewFromSettings_InvalidKey(t *testing.T) {
	_, err := github.NewFromSettings(github.Settings{
		AppID: 1, PrivateKey: []byte("not-a-pem-key"), InstallationID: 1, WebURL: "https://github.com",
	})
	if err == nil || !strings.HasPrefix(err.Error(), "creating github app: ") {
		t.Fatalf("err = %v, want one starting with %q", err, "creating github app: ")
	}
}
