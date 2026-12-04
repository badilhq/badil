package github_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// testAudience is the audience the tests' forges accept.
const testAudience = "badil-test"

// testKeyID is the key ID of the test issuer's signing key.
const testKeyID = "test-key"

// testIssuer is a local OIDC issuer of GitHub Actions ID tokens: it serves a
// discovery document and the JWKS of an RSA key it generates, and mints RS256
// tokens signed with that key.
type testIssuer struct {
	srv *httptest.Server
	key *rsa.PrivateKey
	// jwksURI is the discovery document's jwks_uri, the issuer's /jwks
	// unless a test sets another with setJWKSURI.
	jwksURI atomic.Pointer[string]
	// failDiscovery and failJWKS make the discovery document and the JWKS
	// answer 500.
	failDiscovery atomic.Bool
	failJWKS      atomic.Bool
	// requests counts the requests the issuer answered.
	requests atomic.Int32
}

// newTestIssuer starts an issuer, closed when t ends.
func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	i := &testIssuer{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", i.discovery)
	mux.HandleFunc("GET /jwks", i.jwks)
	i.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(i.srv.Close)
	i.setJWKSURI(i.srv.URL + "/jwks")
	return i
}

// setJWKSURI sets the discovery document's jwks_uri.
func (i *testIssuer) setJWKSURI(uri string) { i.jwksURI.Store(&uri) }

// URL returns the issuer's URL, the tokens' iss.
func (i *testIssuer) URL() string { return i.srv.URL }

// stop closes the issuer: its connections are refused from then on.
func (i *testIssuer) stop() { i.srv.Close() }

func (i *testIssuer) discovery(w http.ResponseWriter, _ *http.Request) {
	if i.failDiscovery.Load() {
		http.Error(w, "down", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                i.srv.URL,
		"jwks_uri":                              *i.jwksURI.Load(),
		"subject_types_supported":               []string{"public"},
		"response_types_supported":              []string{"id_token"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (i *testIssuer) jwks(w http.ResponseWriter, _ *http.Request) {
	if i.failJWKS.Load() {
		http.Error(w, "down", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &i.key.PublicKey, KeyID: testKeyID, Algorithm: "RS256", Use: "sig"},
	}})
}

// tokenClaims are the claims of a token the issuer mints.
type tokenClaims struct {
	Audience     string
	Repository   string
	RepositoryID string
	Actor        string
	// Expired mints a token that expired a minute ago.
	Expired bool
}

// mint returns a GitHub Actions ID token of c, signed by the issuer's key.
func (i *testIssuer) mint(c tokenClaims) (string, error) {
	return signToken(i.key, testKeyID, i.claims(c))
}

// claims returns the JWT claims of c as the issuer mints them.
func (i *testIssuer) claims(c tokenClaims) map[string]any {
	now := time.Now()
	exp := now.Add(5 * time.Minute)
	if c.Expired {
		exp = now.Add(-time.Minute)
	}
	claims := map[string]any{
		"iss": i.srv.URL,
		"aud": c.Audience,
		"sub": "repo:" + c.Repository + ":ref:refs/heads/main",
		"iat": now.Add(-10 * time.Minute).Unix(),
		"nbf": now.Add(-10 * time.Minute).Unix(),
		"exp": exp.Unix(),
	}
	for k, v := range map[string]string{
		"repository": c.Repository, "repository_id": c.RepositoryID, "actor": c.Actor,
	} {
		if v != "" {
			claims[k] = v
		}
	}
	return claims
}

// signToken returns claims as a compact RS256 JWT signed by key with the key
// ID kid.
func signToken(key *rsa.PrivateKey, kid string, claims map[string]any) (string, error) {
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", kid),
	)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	jws, err := signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return jws.CompactSerialize()
}
