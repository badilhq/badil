package github

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	gh "github.com/google/go-github/v71/github"

	"github.com/badilhq/badil/internal/forge"
)

// oidcHTTPTimeout bounds each request to the issuer: discovery and the key
// set.
const oidcHTTPTimeout = 10 * time.Second

// repoCacheTTL is how long the repository a token's repository path names
// (its ID, or that it is not found) is kept.
const repoCacheTTL = 10 * time.Minute

var _ forge.CallerVerifier = (*callerVerifier)(nil)

// callerVerifier is the GitHub forge's caller identity: it verifies GitHub
// Actions ID tokens issued by issuer for audience, and checks their
// repository_id against the repository GitHub has at their repository path.
type callerVerifier struct {
	issuer   string
	audience string
	deploy   bool
	// gh reads the repositories, with the installation token.
	gh *gh.Client
	// transport counts the failed requests to the issuer; client, which
	// discovery and the key set use, sends through it.
	transport *countingTransport
	client    *http.Client
	// now is the clock of the repository cache.
	now func() time.Time

	// discovery guards verifier and makes one discovery at a time.
	discovery sync.Mutex
	// verifier is set once discovery succeeded, nil before.
	verifier *oidc.IDTokenVerifier

	// cacheMu guards repos.
	cacheMu sync.Mutex
	// repos holds the repositories read, by lowercased path.
	repos map[string]cachedRepo
}

// cachedRepo is a repository read from GitHub, or found missing, until
// expires.
type cachedRepo struct {
	found    bool
	id       string
	fullName string
	expires  time.Time
}

// countingTransport counts the transport errors and the non-2xx responses
// of the requests it sends.
//
// The key set is fetched by go-oidc in a background request shared by
// concurrent verifications, so a failed fetch cannot be tied to one
// VerifyCaller call: VerifyCaller compares the count before and after. A
// concurrent call can therefore be misattributed: a bad token verified while
// another call's fetch fails is reported unavailable instead of invalid.
type countingTransport struct {
	base     http.RoundTripper
	failures atomic.Uint64
}

func (t *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err != nil || resp.StatusCode/100 != 2 {
		t.failures.Add(1)
	}
	return resp, err
}

// newCallerVerifier returns the caller identity of s, reading the
// repositories with client. It does not contact the issuer.
func newCallerVerifier(s Settings, client *gh.Client) *callerVerifier {
	transport := &countingTransport{base: http.DefaultTransport}
	return &callerVerifier{
		issuer:    s.OIDCIssuer,
		audience:  s.OIDCAudience,
		deploy:    s.OIDCDeploy,
		gh:        client,
		transport: transport,
		client:    &http.Client{Transport: transport, Timeout: oidcHTTPTimeout},
		now:       time.Now,
		repos:     map[string]cachedRepo{},
	}
}

// DeployAllowed reports whether a verified job may deploy:
// GITHUB_OIDC_DEPLOY.
func (v *callerVerifier) DeployAllowed() bool {
	return v.deploy
}

// idClaims are the claims of a GitHub Actions ID token badil reads.
type idClaims struct {
	Repository   string `json:"repository"`
	RepositoryID string `json:"repository_id"`
	Actor        string `json:"actor"`
}

// VerifyCaller verifies credential as a GitHub Actions ID token: RS256,
// signed by a key of the issuer, for the audience and not expired, with the
// claims repository, repository_id and actor set, and a repository_id that
// is the ID of the repository GitHub has at that path. It returns the
// repository's full name and the actor. A credential that does not verify is
// forge.ErrCallerInvalid; an issuer or a GitHub that could not be reached is
// forge.ErrCallerUnavailable.
func (v *callerVerifier) VerifyCaller(ctx context.Context, credential string) (forge.Caller, error) {
	before := v.transport.failures.Load()
	verifier, err := v.idVerifier(ctx)
	if err != nil {
		return forge.Caller{}, fmt.Errorf("%w: discovery: %w", forge.ErrCallerUnavailable, err)
	}
	token, err := verifier.Verify(ctx, credential)
	if err != nil {
		if v.transport.failures.Load() != before {
			return forge.Caller{}, fmt.Errorf("%w: %w", forge.ErrCallerUnavailable, err)
		}
		return forge.Caller{}, fmt.Errorf("%w: %w", forge.ErrCallerInvalid, err)
	}
	var c idClaims
	if err = token.Claims(&c); err != nil {
		return forge.Caller{}, fmt.Errorf("%w: claims: %w", forge.ErrCallerInvalid, err)
	}
	if c.Repository == "" || c.RepositoryID == "" || c.Actor == "" {
		return forge.Caller{}, fmt.Errorf(
			"%w: repository, repository_id and actor are required",
			forge.ErrCallerInvalid,
		)
	}
	repo, err := v.repo(ctx, c.Repository)
	if err != nil {
		return forge.Caller{}, err
	}
	if !repo.found {
		return forge.Caller{}, fmt.Errorf("%w: repository %s not found", forge.ErrCallerInvalid, c.Repository)
	}
	if repo.id != c.RepositoryID {
		return forge.Caller{}, fmt.Errorf("%w: repository %s has id %s, the token %s",
			forge.ErrCallerInvalid, c.Repository, repo.id, c.RepositoryID)
	}
	return forge.Caller{Repo: repo.fullName, Actor: c.Actor}, nil
}

// idVerifier returns the ID token verifier, reading the issuer's discovery
// document on the first call that finds none. A failed discovery keeps
// nothing, so the next call tries again.
func (v *callerVerifier) idVerifier(ctx context.Context) (*oidc.IDTokenVerifier, error) {
	v.discovery.Lock()
	defer v.discovery.Unlock()
	if v.verifier != nil {
		return v.verifier, nil
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, v.client), v.issuer)
	if err != nil {
		return nil, err
	}
	v.verifier = provider.Verifier(&oidc.Config{ClientID: v.audience, SupportedSigningAlgs: []string{oidc.RS256}})
	return v.verifier, nil
}

// repo returns the repository at path, from the cache when it was read
// within repoCacheTTL. A repository GitHub does not find (404), or a path
// that is not owner/repo, is cached as not found. Any other failure is
// forge.ErrCallerUnavailable and is not cached.
func (v *callerVerifier) repo(ctx context.Context, path string) (cachedRepo, error) {
	key := strings.ToLower(path)
	now := v.now()
	v.cacheMu.Lock()
	cached, ok := v.repos[key]
	v.cacheMu.Unlock()
	if ok && now.Before(cached.expires) {
		return cached, nil
	}
	read := cachedRepo{expires: now.Add(repoCacheTTL)}
	if owner, name, isRepo := splitRepo(path); isRepo {
		r, resp, err := v.gh.Repositories.Get(ctx, owner, name)
		switch {
		case err == nil:
			read.found, read.id, read.fullName = true, strconv.FormatInt(r.GetID(), 10), cmp.Or(r.GetFullName(), path)
		case resp == nil || resp.StatusCode != http.StatusNotFound:
			return cachedRepo{}, fmt.Errorf("%w: read repository %s: %w", forge.ErrCallerUnavailable, path, err)
		}
	}
	v.cacheMu.Lock()
	v.repos[key] = read
	v.cacheMu.Unlock()
	return read, nil
}

// Callers returns the GitHub Actions caller identity, false when
// GITHUB_OIDC_AUDIENCE is unset.
func (f *Forge) Callers() (forge.CallerVerifier, bool) {
	if f.callers == nil {
		return nil, false
	}
	return f.callers, true
}
