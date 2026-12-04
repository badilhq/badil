package github_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/badilhq/badil/internal/fakegithub"
	"github.com/badilhq/badil/internal/forge"
	"github.com/badilhq/badil/internal/forge/forgetest"
	forgegithub "github.com/badilhq/badil/internal/forge/github"
)

const (
	mockWebURL       = "http://git.local:3000"
	mockSecret       = "mock-secret"
	mockInstallation = 7
	mockOwner        = "acme"
	mockRepo         = "web"
)

// TestConformance runs the forge conformance suite for the GitHub forge on
// the mock GitHub.
func TestConformance(t *testing.T) {
	forgetest.Run(t, func(t *testing.T) forgetest.Harness { return newGitHubHarness(t) })
}

// delivery is a webhook delivery the mock sent: its headers and body.
type delivery struct {
	header http.Header
	body   []byte
}

// githubHarness is the forgetest.Harness of the GitHub forge: the forge
// built with NewFromSettings on a mock GitHub, whose control API arranges
// state on acme/web and whose webhooks reach a receiver that keeps them.
type githubHarness struct {
	forge    *forgegithub.Forge
	settings forgegithub.Settings
	mock     *httptest.Server
	// issuer issues the GitHub Actions ID tokens the forge accepts.
	issuer *testIssuer

	mu         sync.Mutex
	deliveries []delivery
	shas       int
}

var _ forgetest.Harness = (*githubHarness)(nil)

// newGitHubHarness starts the mock, the receiver and a test issuer, and
// builds the forge on the mock's API, accepting the issuer's tokens for
// testAudience.
func newGitHubHarness(t *testing.T) *githubHarness {
	t.Helper()
	h := &githubHarness{}
	receiver := httptest.NewServer(http.HandlerFunc(h.receive))
	t.Cleanup(receiver.Close)
	h.mock = httptest.NewServer(fakegithub.New(fakegithub.Config{
		WebURL:         mockWebURL,
		WebhookURL:     receiver.URL + "/webhooks/github",
		WebhookSecret:  mockSecret,
		InstallationID: mockInstallation,
		AppSlug:        "badil-mock",
		BotUserID:      1,
	}).Handler())
	t.Cleanup(h.mock.Close)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	h.settings = forgegithub.Settings{
		AppID: 1,
		PrivateKey: pem.EncodeToMemory(
			&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
		),
		WebhookSecret:  mockSecret,
		InstallationID: mockInstallation,
		WebURL:         mockWebURL,
		APIURL:         h.mock.URL + "/api/v3/",
		OIDCAudience:   testAudience,
	}
	h.issuer = newTestIssuer(t)
	h.settings.OIDCIssuer = h.issuer.URL()
	if h.forge, err = forgegithub.NewFromSettings(h.settings); err != nil {
		t.Fatalf("NewFromSettings: %v", err)
	}
	return h
}

// receive keeps a webhook delivery and answers 200.
func (h *githubHarness) receive(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	h.deliveries = append(h.deliveries, delivery{header: r.Header.Clone(), body: body})
	h.mu.Unlock()
}

// takeDelivery returns the last delivery received as a request to badil's
// webhook route, and forgets every delivery received.
func (h *githubHarness) takeDelivery(ctx context.Context) (*http.Request, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.deliveries) == 0 {
		return nil, errors.New("no webhook received")
	}
	d := h.deliveries[len(h.deliveries)-1]
	h.deliveries = nil
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/webhooks/github", bytes.NewReader(d.body))
	req.Header = d.header.Clone()
	return req, nil
}

// newSHA returns a new commit SHA.
func (h *githubHarness) newSHA() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.shas++
	return fmt.Sprintf("%040x", h.shas)
}

// controlAnswer is a control call's answer.
type controlAnswer struct {
	PullRequest struct {
		Number int `json:"number"`
	} `json:"pull_request"`
	Webhook struct {
		Event  string `json:"event"`
		Status int    `json:"status"`
		Error  string `json:"error"`
	} `json:"webhook"`
}

// control calls the mock's control API with body encoded as JSON (none when
// nil) and decodes its answer into out, when not nil. A status other than
// 2xx is an error.
func (h *githubHarness) control(ctx context.Context, method, path string, body, out any) error {
	var in io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.mock.URL+path, in)
	if err != nil {
		return err
	}
	resp, err := h.mock.Client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: status %d, body %s", method, path, resp.StatusCode, b)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

// deliver makes a control call that sends a webhook, and returns the call's
// answer and the delivery.
func (h *githubHarness) deliver(
	ctx context.Context, method, path string, body any,
) (controlAnswer, *http.Request, error) {
	var ans controlAnswer
	if err := h.control(ctx, method, path, body, &ans); err != nil {
		return ans, nil, err
	}
	if ans.Webhook.Status != http.StatusOK || ans.Webhook.Error != "" {
		return ans, nil, fmt.Errorf("%s %s: webhook %+v, want status 200", method, path, ans.Webhook)
	}
	d, err := h.takeDelivery(ctx)
	return ans, d, err
}

// pullPath is the control path of pull request number of acme/web.
func pullPath(number int, rest string) string {
	return fmt.Sprintf("/_mock/repos/%s/%s/pulls/%d%s", mockOwner, mockRepo, number, rest)
}

func (h *githubHarness) Provider() forge.Provider { return h.forge }

func (*githubHarness) Repo() string { return mockOwner + "/" + mockRepo }

func (*githubHarness) RepoURL() string { return mockWebURL + "/" + mockOwner + "/" + mockRepo }

// DefaultBranch returns main, the default branch of every mock repository.
func (*githubHarness) DefaultBranch() string { return "main" }

// openFile is a file of the open call.
type openFile struct {
	Filename         string `json:"filename"`
	Status           string `json:"status,omitempty"`
	PreviousFilename string `json:"previous_filename,omitempty"`
}

func (h *githubHarness) OpenPullRequest(ctx context.Context, pr forgetest.NewPullRequest) (forgetest.Opened, error) {
	files := make([]openFile, 0, len(pr.Files))
	for _, f := range pr.Files {
		of := openFile{Filename: f.Filename, PreviousFilename: f.PreviousFilename}
		if f.PreviousFilename != "" {
			of.Status = "renamed"
		}
		files = append(files, of)
	}
	sha := h.newSHA()
	ans, d, err := h.deliver(ctx, http.MethodPost, "/_mock/repos/"+mockOwner+"/"+mockRepo+"/pulls", map[string]any{
		"head_ref": pr.HeadRef, "head_sha": sha, "author": pr.Author, "labels": pr.Labels, "fork": pr.Fork,
		"files": files,
	})
	if err != nil {
		return forgetest.Opened{}, err
	}
	return forgetest.Opened{Number: ans.PullRequest.Number, HeadSHA: sha, Delivery: d}, nil
}

func (h *githubHarness) PushPullRequest(ctx context.Context, number int) (forgetest.Pushed, error) {
	sha := h.newSHA()
	_, d, err := h.deliver(ctx, http.MethodPost, pullPath(number, "/push"), map[string]any{"head_sha": sha})
	if err != nil {
		return forgetest.Pushed{}, err
	}
	return forgetest.Pushed{SHA: sha, Delivery: d}, nil
}

func (h *githubHarness) AddLabel(ctx context.Context, number int, label, sender string) (*http.Request, error) {
	_, d, err := h.deliver(ctx, http.MethodPost, pullPath(number, "/labels"),
		map[string]any{"name": label, "sender": sender})
	return d, err
}

func (h *githubHarness) RemoveLabel(ctx context.Context, number int, label string) (*http.Request, error) {
	_, d, err := h.deliver(ctx, http.MethodDelete, pullPath(number, "/labels/"+label), nil)
	return d, err
}

func (h *githubHarness) ClosePullRequest(ctx context.Context, number int) (*http.Request, error) {
	_, d, err := h.deliver(ctx, http.MethodPost, pullPath(number, "/close"), nil)
	return d, err
}

func (h *githubHarness) ReopenPullRequest(ctx context.Context, number int) (*http.Request, error) {
	_, d, err := h.deliver(ctx, http.MethodPost, pullPath(number, "/reopen"), nil)
	return d, err
}

func (h *githubHarness) Comment(ctx context.Context, number int, user, body string) (*http.Request, error) {
	_, d, err := h.deliver(ctx, http.MethodPost, pullPath(number, "/comments"),
		map[string]any{"user": user, "body": body})
	return d, err
}

func (h *githubHarness) PushRepository(ctx context.Context, ref string, deleted bool) (forgetest.Pushed, error) {
	sha := h.newSHA()
	_, d, err := h.deliver(ctx, http.MethodPost, "/_mock/repos/"+mockOwner+"/"+mockRepo+"/push",
		map[string]any{"ref": ref, "after": sha, "deleted": deleted})
	if err != nil {
		return forgetest.Pushed{}, err
	}
	return forgetest.Pushed{SHA: sha, Delivery: d}, nil
}

func (h *githubHarness) SetPermission(ctx context.Context, login string, role forgetest.Role) error {
	return h.control(ctx, http.MethodPut,
		"/_mock/repos/"+mockOwner+"/"+mockRepo+"/collaborators/"+login+"/permission",
		map[string]any{"permission": string(role)}, nil)
}

func (h *githubHarness) BadilComments(ctx context.Context, number int) ([]string, error) {
	var comments []struct {
		Body string `json:"body"`
	}
	if err := h.control(ctx, http.MethodGet, pullPath(number, "/comments"), nil, &comments); err != nil {
		return nil, err
	}
	bodies := make([]string, 0, len(comments))
	for _, c := range comments {
		bodies = append(bodies, c.Body)
	}
	return bodies, nil
}

// MintCredential mints a GitHub Actions ID token of acme/web, its
// repository_id read from the mock's GET /repos/acme/web.
func (h *githubHarness) MintCredential(ctx context.Context, c forgetest.Credential) (string, error) {
	id, err := h.repoID(ctx)
	if err != nil {
		return "", err
	}
	if c.StaleRepoID {
		id++
	}
	audience := testAudience
	if c.WrongAudience {
		audience = "https://github.com/" + mockOwner
	}
	return h.issuer.mint(tokenClaims{
		Audience: audience, Repository: mockOwner + "/" + mockRepo, RepositoryID: strconv.FormatInt(id, 10),
		Actor: c.Actor, Expired: c.Expired,
	})
}

// StopIssuer closes the test issuer.
func (h *githubHarness) StopIssuer(context.Context) error {
	h.issuer.stop()
	return nil
}

// repoID returns acme/web's id, read from the mock's API with an
// installation token it issues.
func (h *githubHarness) repoID(ctx context.Context) (int64, error) {
	var tok struct {
		Token string `json:"token"`
	}
	path := fmt.Sprintf("/api/v3/app/installations/%d/access_tokens", mockInstallation)
	if err := h.api(ctx, http.MethodPost, path, "Bearer jwt", &tok); err != nil {
		return 0, err
	}
	var repo struct {
		ID int64 `json:"id"`
	}
	err := h.api(ctx, http.MethodGet, "/api/v3/repos/"+mockOwner+"/"+mockRepo, "token "+tok.Token, &repo)
	return repo.ID, err
}

// api calls the mock's API path with auth and decodes its 2xx answer into
// out.
func (h *githubHarness) api(ctx context.Context, method, path, auth string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, h.mock.URL+path, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	resp, err := h.mock.Client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: status %d", method, path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// BadSignature returns a push delivery whose X-Hub-Signature-256 is not the
// body's.
func (h *githubHarness) BadSignature(ctx context.Context) (*http.Request, error) {
	p, err := h.PushRepository(ctx, "refs/heads/main", false)
	if err != nil {
		return nil, err
	}
	p.Delivery.Header.Set("X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64))
	return p.Delivery, nil
}
