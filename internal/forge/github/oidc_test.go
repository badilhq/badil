package github_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/badilhq/badil/internal/fakegithub"
	"github.com/badilhq/badil/internal/forge"
	forgegithub "github.com/badilhq/badil/internal/forge/github"
)

// oidcEnv is a GitHub forge with a caller identity, on a mock GitHub and a
// test issuer. The mock's repository reads can be failed by path, and are
// counted.
type oidcEnv struct {
	forge  *forgegithub.Forge
	issuer *testIssuer
	mock   *httptest.Server

	mu sync.Mutex
	// repoStatus answers the repository read of a path with a status.
	repoStatus map[string]int
	// repoReads counts the repository reads by path.
	repoReads map[string]int
	// webID is acme/web's id on the mock.
	webID string
}

// newOIDCEnv builds the forge with GITHUB_OIDC_DEPLOY deploy.
func newOIDCEnv(t *testing.T, deploy bool) *oidcEnv {
	t.Helper()
	e := &oidcEnv{issuer: newTestIssuer(t), repoStatus: map[string]int{}, repoReads: map[string]int{}}
	mock := fakegithub.New(fakegithub.Config{
		WebURL: mockWebURL, WebhookURL: "http://127.0.0.1:1/webhooks/github", WebhookSecret: mockSecret,
		InstallationID: mockInstallation, AppSlug: "badil-mock", BotUserID: 1,
	}).Handler()
	e.mock = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			e.mu.Lock()
			e.repoReads[r.URL.Path]++
			status := e.repoStatus[r.URL.Path]
			e.mu.Unlock()
			if status != 0 {
				http.Error(w, `{"message":"failed"}`, status)
				return
			}
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(e.mock.Close)
	s := mockSettings(t, e.mock, mockWebURL, mockInstallation)
	s.OIDCIssuer, s.OIDCAudience, s.OIDCDeploy = e.issuer.URL(), testAudience, deploy
	var err error
	if e.forge, err = forgegithub.NewFromSettings(s); err != nil {
		t.Fatalf("NewFromSettings: %v", err)
	}
	e.webID = strconv.FormatInt(mockRepoID(t, e.mock, mockOwner+"/"+mockRepo), 10)
	e.mu.Lock()
	clear(e.repoReads)
	e.mu.Unlock()
	return e
}

// mockRepoID returns the id of the mock's repository path, read with an
// installation token of the mock.
func mockRepoID(t *testing.T, mock *httptest.Server, path string) int64 {
	t.Helper()
	var tok struct {
		Token string `json:"token"`
	}
	mockAPI(t, mock, http.MethodPost, "/app/installations/"+strconv.Itoa(mockInstallation)+"/access_tokens",
		"Bearer jwt", &tok)
	var repo struct {
		ID int64 `json:"id"`
	}
	mockAPI(t, mock, http.MethodGet, "/repos/"+path, "token "+tok.Token, &repo)
	return repo.ID
}

// mockAPI calls the mock's API path with auth and decodes its 2xx answer
// into out.
func mockAPI(t *testing.T, mock *httptest.Server, method, path, auth string, out any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, mock.URL+"/api/v3"+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", auth)
	resp, err := mock.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("%s %s: status %d", method, path, resp.StatusCode)
	}
	if err = json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

// reads returns the number of reads of the repository path since the forge
// was built.
func (e *oidcEnv) reads(path string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repoReads["/api/v3/repos/"+path]
}

// failRepo answers the reads of the repository path with status, 0 to stop.
func (e *oidcEnv) failRepo(path string, status int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.repoStatus["/api/v3/repos/"+path] = status
}

// callers returns the forge's caller identity.
func (e *oidcEnv) callers(t *testing.T) forge.CallerVerifier {
	t.Helper()
	c, ok := e.forge.Callers()
	if !ok {
		t.Fatal("Callers() = false, want the caller identity")
	}
	return c
}

// valid returns the claims of a valid token of acme/web run by octocat.
func (e *oidcEnv) valid() tokenClaims {
	return tokenClaims{
		Audience: testAudience, Repository: mockOwner + "/" + mockRepo, RepositoryID: e.webID, Actor: "octocat",
	}
}

// mint mints c, failing t on an error.
func (e *oidcEnv) mint(t *testing.T, c tokenClaims) string {
	t.Helper()
	tok, err := e.issuer.mint(c)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// verify verifies credential, failing t unless the error is want (nil for
// success).
func (e *oidcEnv) verify(t *testing.T, credential string, want error) forge.Caller {
	t.Helper()
	got, err := e.callers(t).VerifyCaller(t.Context(), credential)
	if want == nil && err != nil || want != nil && !errors.Is(err, want) {
		t.Fatalf("VerifyCaller error = %v, want %v", err, want)
	}
	return got
}

// TestCallers_Off checks that a forge without GITHUB_OIDC_AUDIENCE has no
// caller identity.
func TestCallers_Off(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	f, err := forgegithub.NewFromSettings(mockSettings(t, srv, mockWebURL, 1))
	if err != nil {
		t.Fatalf("NewFromSettings: %v", err)
	}
	if c, ok := f.Callers(); ok || c != nil {
		t.Errorf("Callers() = %v, %v; want nil, false", c, ok)
	}
}

// TestVerifyCaller_Valid checks a valid token's caller, DeployAllowed and
// that the issuer is contacted only on the first verification.
func TestVerifyCaller_Valid(t *testing.T) {
	for _, deploy := range []bool{false, true} {
		t.Run(strconv.FormatBool(deploy), func(t *testing.T) {
			e := newOIDCEnv(t, deploy)
			if got := e.callers(t).DeployAllowed(); got != deploy {
				t.Errorf("DeployAllowed() = %v, want %v", got, deploy)
			}
			if n := e.issuer.requests.Load(); n != 0 {
				t.Fatalf("the issuer got %d requests before any verification, want none", n)
			}
			got := e.verify(t, e.mint(t, e.valid()), nil)
			if want := (forge.Caller{Repo: "acme/web", Actor: "octocat"}); got != want {
				t.Errorf("VerifyCaller = %+v, want %+v", got, want)
			}
		})
	}
}

// TestVerifyCaller_Invalid checks each credential that does not verify.
func TestVerifyCaller_Invalid(t *testing.T) {
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		token func(e *oidcEnv) string
	}{
		{"not a token", func(*oidcEnv) string { return "not-a-token" }},
		{"wrong audience", func(e *oidcEnv) string {
			c := e.valid()
			c.Audience = "https://github.com/acme"
			return e.mint(t, c)
		}},
		{"expired", func(e *oidcEnv) string {
			c := e.valid()
			c.Expired = true
			return e.mint(t, c)
		}},
		{"unknown key", func(e *oidcEnv) string {
			tok, signErr := signToken(otherKey, "other-key", e.issuer.claims(e.valid()))
			if signErr != nil {
				t.Fatal(signErr)
			}
			return tok
		}},
		{"other key with the issuer's key id", func(e *oidcEnv) string {
			tok, signErr := signToken(otherKey, testKeyID, e.issuer.claims(e.valid()))
			if signErr != nil {
				t.Fatal(signErr)
			}
			return tok
		}},
		{"no repository", func(e *oidcEnv) string {
			c := e.valid()
			c.Repository = ""
			return e.mint(t, c)
		}},
		{"no repository_id", func(e *oidcEnv) string {
			c := e.valid()
			c.RepositoryID = ""
			return e.mint(t, c)
		}},
		{"no actor", func(e *oidcEnv) string {
			c := e.valid()
			c.Actor = ""
			return e.mint(t, c)
		}},
		{"stale repository id", func(e *oidcEnv) string {
			c := e.valid()
			c.RepositoryID += "0"
			return e.mint(t, c)
		}},
		{"repository not found", func(e *oidcEnv) string {
			e.failRepo("acme/gone", http.StatusNotFound)
			c := e.valid()
			c.Repository = "acme/gone"
			return e.mint(t, c)
		}},
		{"repository not owner/repo", func(e *oidcEnv) string {
			c := e.valid()
			c.Repository = "acme/platform/web"
			return e.mint(t, c)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOIDCEnv(t, false)
			e.verify(t, tc.token(e), forge.ErrCallerInvalid)
		})
	}
}

// TestVerifyCaller_Unavailable checks that an issuer or a GitHub that cannot
// be reached is forge.ErrCallerUnavailable.
func TestVerifyCaller_Unavailable(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	cases := []struct {
		name    string
		arrange func(e *oidcEnv)
	}{
		{"discovery 500", func(e *oidcEnv) { e.issuer.failDiscovery.Store(true) }},
		{"issuer refused", func(e *oidcEnv) { e.issuer.stop() }},
		{"jwks 500", func(e *oidcEnv) { e.issuer.failJWKS.Store(true) }},
		{"jwks refused", func(e *oidcEnv) { e.issuer.setJWKSURI(closed.URL + "/jwks") }},
		{"repository read 500", func(e *oidcEnv) { e.failRepo("acme/web", http.StatusBadGateway) }},
		{"repository read 403", func(e *oidcEnv) { e.failRepo("acme/web", http.StatusForbidden) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newOIDCEnv(t, false)
			tok := e.mint(t, e.valid())
			tc.arrange(e)
			e.verify(t, tok, forge.ErrCallerUnavailable)
		})
	}
}

// TestVerifyCaller_DiscoveryRetried checks that a failed discovery is tried
// again on the next verification, which then succeeds, and that a
// successful one is kept.
func TestVerifyCaller_DiscoveryRetried(t *testing.T) {
	e := newOIDCEnv(t, false)
	tok := e.mint(t, e.valid())
	e.issuer.failDiscovery.Store(true)
	e.verify(t, tok, forge.ErrCallerUnavailable)
	e.verify(t, tok, forge.ErrCallerUnavailable)
	e.issuer.failDiscovery.Store(false)
	e.verify(t, tok, nil)
	e.issuer.failDiscovery.Store(true)
	e.verify(t, tok, nil)
}

// TestVerifyCaller_RepoCache checks the repository cache: one read for two
// verifications within 10 minutes, a new read after, a not found cached and
// a failed read not cached.
func TestVerifyCaller_RepoCache(t *testing.T) {
	t.Run("found", func(t *testing.T) {
		e := newOIDCEnv(t, false)
		now := time.Now()
		forgegithub.SetCallerClock(e.forge, func() time.Time { return now })
		tok := e.mint(t, e.valid())
		e.verify(t, tok, nil)
		now = now.Add(10*time.Minute - time.Second)
		e.verify(t, tok, nil)
		if n := e.reads("acme/web"); n != 1 {
			t.Errorf("repository reads within 10 minutes = %d, want 1", n)
		}
		now = now.Add(time.Second)
		e.verify(t, tok, nil)
		if n := e.reads("acme/web"); n != 2 {
			t.Errorf("repository reads after 10 minutes = %d, want 2", n)
		}
	})
	t.Run("not found", func(t *testing.T) {
		e := newOIDCEnv(t, false)
		e.failRepo("acme/gone", http.StatusNotFound)
		c := e.valid()
		c.Repository = "acme/gone"
		tok := e.mint(t, c)
		e.verify(t, tok, forge.ErrCallerInvalid)
		e.verify(t, tok, forge.ErrCallerInvalid)
		if n := e.reads("acme/gone"); n != 1 {
			t.Errorf("repository reads = %d, want 1", n)
		}
	})
	t.Run("failed read", func(t *testing.T) {
		e := newOIDCEnv(t, false)
		tok := e.mint(t, e.valid())
		e.failRepo("acme/web", http.StatusInternalServerError)
		e.verify(t, tok, forge.ErrCallerUnavailable)
		e.failRepo("acme/web", 0)
		e.verify(t, tok, nil)
		if n := e.reads("acme/web"); n != 2 {
			t.Errorf("repository reads = %d, want 2", n)
		}
	})
}
