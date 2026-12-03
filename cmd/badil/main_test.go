package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/badilhq/badil/internal/config"
	"github.com/badilhq/badil/internal/forge"
	forgegithub "github.com/badilhq/badil/internal/forge/github"
	"github.com/badilhq/badil/internal/store"
)

// fakeGitHubAPI returns a GitHub API test server serving, under /api/v3/,
// installation 67890's token, GET /app of the App badil-dev, its bot user and
// acme/front#7, and the requests it received, as "<method> <path>".
func fakeGitHubAPI(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		switch r.URL.Path {
		case "/api/v3/app/installations/67890/access_tokens":
			body = map[string]any{
				"token":      "ghs_installation",
				"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			}
		case "/api/v3/app":
			body = map[string]any{"id": 12345, "slug": "badil-dev"}
		case "/api/v3/users/badil-dev[bot]":
			body = map[string]any{"id": 348525889, "login": "badil-dev[bot]"}
		case "/api/v3/repos/acme/front/pulls/7":
			body = map[string]any{"number": 7, "html_url": "http://gitea.local:3000/acme/front/pull/7"}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &requests
}

// setForgeEnv sets the neutral settings and the GITHUB_* settings of the
// App 12345, installation 67890, with a fresh private key, the web base
// webURL and the API base apiURL, plus extra, for the length of t.
func setForgeEnv(t *testing.T, webURL, apiURL string, extra map[string]string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	env := map[string]string{
		"FORGE":                   "",
		"GITOPS_REPO_URL":         "https://github.com/acme/gitops.git",
		"GITOPS_REPO_TOKEN":       "gitops-secret",
		"GITOPS_REPO_USERNAME":    "",
		"GITOPS_COMMIT_NAME":      "",
		"GITOPS_COMMIT_EMAIL":     "",
		"GITOPS_SIGNING_KEY":      "",
		"GITHUB_APP_ID":           "12345",
		"GITHUB_PRIVATE_KEY_PATH": "",
		"GITHUB_PRIVATE_KEY":      string(pemKey),
		"GITHUB_WEBHOOK_SECRET":   "secret",
		"GITHUB_INSTALLATION_ID":  "67890",
		"GITHUB_URL":              webURL,
		"GITHUB_API_URL":          apiURL,
	}
	maps.Copy(env, extra)
	for k, v := range env {
		t.Setenv(k, v)
	}
}

// mustNewProvider runs serve's startup: config.Load, then newProvider,
// failing t on an error.
func mustNewProvider(t *testing.T) (*config.Config, forge.Provider) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	p, err := newProvider(t.Context(), cfg)
	if err != nil {
		t.Fatalf("newProvider: %v", err)
	}
	return cfg, p
}

// TestNewProvider_Startup checks that FORGE unset, empty or github builds
// the GitHub forge, and that its startup check (GET /app, then the
// installation token) is its only API call.
func TestNewProvider_Startup(t *testing.T) {
	for _, value := range []string{"", "github"} {
		t.Run("FORGE="+value, func(t *testing.T) {
			srv, requests := fakeGitHubAPI(t)
			setForgeEnv(t, "https://github.com", srv.URL+"/api/v3/", map[string]string{"FORGE": value})
			_, p := mustNewProvider(t)
			if _, ok := p.(*forgegithub.Forge); !ok || p.Name() != "github" {
				t.Errorf("provider = %T named %q, want *forgegithub.Forge named github", p, p.Name())
			}
			want := []string{"GET /api/v3/app", "POST /api/v3/app/installations/67890/access_tokens"}
			if !slices.Equal(*requests, want) {
				t.Errorf("requests = %q, want %q", *requests, want)
			}
		})
	}
}

// TestNewProvider_Errors checks that a GITHUB_* setting's error reads as
// before, that a failed startup check is a github app check error, and that
// config.Load runs before the GitHub settings are read.
func TestNewProvider_Errors(t *testing.T) {
	srv, _ := fakeGitHubAPI(t)

	t.Run("github setting", func(t *testing.T) {
		setForgeEnv(t, "https://github.com", srv.URL+"/api/v3/", map[string]string{"GITHUB_APP_ID": ""})
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		_, err = newProvider(t.Context(), cfg)
		if want := "loading config: GITHUB_APP_ID is required"; err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})
	t.Run("startup check", func(t *testing.T) {
		setForgeEnv(t, "https://github.com", srv.URL+"/api/v3/", map[string]string{"GITHUB_INSTALLATION_ID": "2"})
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		_, err = newProvider(t.Context(), cfg)
		if err == nil || !strings.HasPrefix(err.Error(), "github app check: installation 2 token: ") {
			t.Fatalf("err = %v, want a github app check error on installation 2's token", err)
		}
	})
	t.Run("config first", func(t *testing.T) {
		setForgeEnv(t, "https://github.com", srv.URL+"/api/v3/",
			map[string]string{"FORGE": "gitlab", "GITHUB_APP_ID": ""})
		_, err := config.Load()
		if want := `FORGE must be one of: github, got "gitlab"`; err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})
}

// TestCommitIdentity_CustomAPIURL checks that with GITHUB_API_URL on a test
// server, with or without its api/v3/ suffix, the startup check (GET /app and
// a token of its own), GET /app, the installation token of the forge's
// client, GET /users/<slug>[bot] and a forge call all reach it under one path
// prefix, and that the forge and the bot email follow GITHUB_URL.
func TestCommitIdentity_CustomAPIURL(t *testing.T) {
	want := []string{
		"GET /api/v3/app",
		"POST /api/v3/app/installations/67890/access_tokens",
		"GET /api/v3/app",
		"POST /api/v3/app/installations/67890/access_tokens",
		"GET /api/v3/users/badil-dev[bot]",
		"GET /api/v3/repos/acme/front/pulls/7",
	}
	for _, suffix := range []string{"/api/v3/", "/"} {
		t.Run(suffix, func(t *testing.T) {
			srv, requests := fakeGitHubAPI(t)
			setForgeEnv(t, "http://gitea.local:3000", srv.URL+suffix, nil)
			cfg, p := mustNewProvider(t)
			identity, err := commitIdentity(t.Context(), p, cfg)
			if err != nil {
				t.Fatalf("commitIdentity: %v", err)
			}
			pr, err := p.GetPullRequest(t.Context(), "acme/front", 7)
			if err != nil {
				t.Fatalf("GetPullRequest: %v", err)
			}
			if !slices.Equal(*requests, want) {
				t.Errorf("requests = %q, want %q", *requests, want)
			}
			wantID := store.CommitIdentity{
				Name: "badil-dev[bot]", Email: "348525889+badil-dev[bot]@users.noreply.gitea.local",
			}
			if identity != wantID {
				t.Errorf("identity = %+v, want %+v", identity, wantID)
			}
			if r, n, ok := p.ParsePRURL(pr.URL); !ok || r != "acme/front" || n != 7 {
				t.Errorf("ParsePRURL(%q) = %q, %d, %v; want acme/front, 7, true", pr.URL, r, n, ok)
			}
		})
	}
}

// TestCommitIdentity_Configured checks that with GITOPS_COMMIT_NAME and
// GITOPS_COMMIT_EMAIL set, they are the gitops commit identity and the App's
// bot is not looked up.
func TestCommitIdentity_Configured(t *testing.T) {
	srv, requests := fakeGitHubAPI(t)
	setForgeEnv(t, "https://github.com", srv.URL+"/api/v3/", map[string]string{
		"GITOPS_COMMIT_NAME": "badil-gitops", "GITOPS_COMMIT_EMAIL": "badil-gitops@users.noreply.github.com",
	})
	cfg, p := mustNewProvider(t)
	checked := len(*requests)
	identity, err := commitIdentity(t.Context(), p, cfg)
	if err != nil {
		t.Fatalf("commitIdentity: %v", err)
	}
	want := store.CommitIdentity{Name: "badil-gitops", Email: "badil-gitops@users.noreply.github.com"}
	if identity != want {
		t.Errorf("identity = %+v, want %+v", identity, want)
	}
	if got := (*requests)[checked:]; len(got) != 0 {
		t.Errorf("requests after the startup check = %q, want none", got)
	}
}
