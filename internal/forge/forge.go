// Package forge defines what badil needs from the forge hosting the service
// repos: pull request reads, the preview comment and webhook deliveries,
// through neutral types. A repository is named by its path on the forge, of
// any depth (owner/repo on GitHub, group/.../repo elsewhere); two paths
// name the same repository when they are equal ignoring case.
package forge

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// Sentinel errors. Callers test them with errors.Is.
var (
	// ErrUnverified is a webhook delivery whose signature is missing or bad.
	ErrUnverified = errors.New("forge: webhook signature rejected")
	// ErrForbidden is a webhook delivery the forge's adapter does not allow,
	// such as one sent for another tenant of the forge.
	ErrForbidden = errors.New("forge: delivery not allowed")
	// ErrNotFound is a pull request, or a comment target, that does not
	// exist.
	ErrNotFound = errors.New("forge: not found")
	// ErrUnauthorized is a request the forge refused for its credentials.
	ErrUnauthorized = errors.New("forge: unauthorized")
	// ErrCallerInvalid is a caller credential that does not verify, for any
	// reason: not a credential of the forge, a bad signature, another
	// audience, expired, or a repository that does not match.
	ErrCallerInvalid = errors.New("forge: caller credential rejected")
	// ErrCallerUnavailable is a caller credential that could not be verified
	// because the issuer or the forge could not be reached.
	ErrCallerUnavailable = errors.New("forge: caller verification unavailable")
)

// Forge reads pull requests, upserts badil's comment on them and owns the
// forge's repo and pull request URL rules.
type Forge interface {
	// GetPullRequest reads repo#number, repo being the repository's path on
	// the forge. Lookup failures are returned as errors.
	GetPullRequest(ctx context.Context, repo string, number int) (*PullRequest, error)
	// ListChangedFiles lists the files repo#number changes, every page. The
	// bool is false when the list is incomplete: the PR changes more files
	// than the forge lists. A failure on any page is returned as an error.
	ListChangedFiles(ctx context.Context, repo string, number int) (files []ChangedFile, complete bool, err error)
	// ListOpenPullRequests lists the open pull requests of repo, every page.
	// A failure on any page is returned as an error.
	ListOpenPullRequests(ctx context.Context, repo string) ([]PullRequest, error)
	// LabelledBy returns who last added one of labels to repo#number: the
	// actor's login and the label name of the newest labeled event of the
	// issue whose label name equals one of labels, reading every page of its
	// events. The bool is false when no such event exists. A failure on any
	// page is returned as an error.
	LabelledBy(ctx context.Context, repo string, number int, labels []string) (string, string, bool, error)
	// CanWrite reports whether login has write access to repo: the write,
	// maintain or admin role. A login the forge does not know (ErrNotFound)
	// has none, and no error is returned.
	CanWrite(ctx context.Context, repo, login string) (bool, error)
	// UpsertComment posts body as badil's comment on repo#number: the
	// existing one is updated, or a new one is created.
	UpsertComment(ctx context.Context, repo string, number int, body string) error
	// ParseRepoURL returns the repository path of u, a git URL of a
	// repository on the forge's host. ok is false for any other URL.
	ParseRepoURL(u string) (repo string, ok bool)
	// ParsePRURL returns the repository path and number of u, a pull request
	// URL on the forge's host. ok is false for any other URL.
	ParsePRURL(u string) (repo string, number int, ok bool)
	// CommitURL returns the web URL of commit sha of repo.
	CommitURL(repo, sha string) string
}

// WebhookParser verifies, parses and checks the forge's webhook deliveries.
type WebhookParser interface {
	// Name is the forge's name: the FORGE value that selects it and the
	// segment of its webhook route, /webhooks/<name>.
	Name() string
	// ParseWebhook verifies, parses and checks a webhook delivery. A bad or
	// missing signature returns ErrUnverified and a zero Event. Otherwise the
	// Event has its Name, also with a parse error, or with ErrForbidden for a
	// delivery the adapter does not allow. The adapter translates the
	// forge's deliveries into these neutral events.
	ParseWebhook(r *http.Request) (Event, error)
}

// Provider is a forge as badil's composition root builds it: the port, its
// webhook parser, and badil's defaults on the forge.
type Provider interface {
	Forge
	WebhookParser
	// CommitIdentity returns badil's identity on the forge, the author and
	// committer of the gitops commits when GITOPS_COMMIT_NAME and
	// GITOPS_COMMIT_EMAIL are unset.
	CommitIdentity(ctx context.Context) (name, email string, err error)
	// GitUsername returns the basic-auth username of GITOPS_REPO_TOKEN when
	// GITOPS_REPO_USERNAME is unset.
	GitUsername() string
	// Callers returns the forge's caller identity, the verifier of the CI
	// jobs' credentials. The bool is false when it is not configured.
	Callers() (CallerVerifier, bool)
}

// Caller is a verified CI job: the repository it runs for and the login
// that ran it.
type Caller struct {
	// Repo is the repository's path, as the forge writes it.
	Repo string
	// Actor is the login that ran the job.
	Actor string
}

// CallerVerifier verifies the credentials CI jobs present to badil's API.
type CallerVerifier interface {
	// VerifyCaller verifies credential and returns the job it names. Its
	// errors wrap ErrCallerInvalid or ErrCallerUnavailable.
	VerifyCaller(ctx context.Context, credential string) (Caller, error)
	// DeployAllowed reports whether a verified caller may deploy.
	DeployAllowed() bool
}

// PullRequest is the state of a pull request as read from the forge.
type PullRequest struct {
	// Open is true when the state is open; a merged PR is closed.
	Open    bool
	HeadRef string
	HeadSHA string
	// Author is the PR author's login.
	Author string
	// URL is the PR's html_url.
	URL string
	// Labels holds the names of the PR's labels.
	Labels []string
	// Repo is the base repository's path on the forge.
	Repo string
	// HeadRepo is the head repository's path; it differs from Repo on a
	// fork PR.
	HeadRepo string
	// Number is the PR's number in Repo.
	Number int
}

// Fork reports whether p's head repository is not its base repository.
func (p PullRequest) Fork() bool {
	return !strings.EqualFold(p.HeadRepo, p.Repo)
}

// ChangedFile is a file a pull request changes, its path relative to the
// repository root. PreviousFilename is its path before a rename, empty
// otherwise.
type ChangedFile struct {
	Filename         string
	PreviousFilename string
}

// Kind is what a webhook delivery is to badil.
type Kind int

// Kinds of webhook deliveries.
const (
	// KindOther is a delivery badil does not act on.
	KindOther Kind = iota
	// KindPullRequest is a pull request delivery; Event.PullRequest is set.
	KindPullRequest
	// KindPush is a push delivery; Event.Push is set.
	KindPush
	// KindComment is a new comment on a pull request; Event.Comment is set.
	KindComment
)

// Names of webhook deliveries, the event label of the webhook deliveries
// metric.
const (
	// EventPullRequest is a pull request delivery, acted on or not.
	EventPullRequest = "pull_request"
	// EventPush is a push delivery.
	EventPush = "push"
	// EventComment is a comment delivery, acted on or not.
	EventComment = "comment"
	// EventOther is any other delivery.
	EventOther = "other"
)

// Actions of a pull request event.
const (
	// ActionOpened is a pull request opened.
	ActionOpened = "opened"
	// ActionReopened is a closed pull request reopened.
	ActionReopened = "reopened"
	// ActionUpdated is a pull request with a new head, a label change, or
	// both: PullRequestEvent.NewHead, LabelsAdded and LabelsRemoved say
	// which. An adapter never sends one without any of them.
	ActionUpdated = "updated"
	// ActionClosed is a pull request closed, merged or not.
	ActionClosed = "closed"
)

// Event is a webhook delivery.
type Event struct {
	// Name is the delivery's event, the event label of the webhook
	// deliveries metric: EventPullRequest, EventPush, EventComment or
	// EventOther.
	Name string
	Kind Kind
	// PullRequest is set when Kind is KindPullRequest.
	PullRequest PullRequestEvent
	// Push is set when Kind is KindPush.
	Push PushEvent
	// Comment is set when Kind is KindComment.
	Comment CommentEvent
}

// PullRequestEvent is a pull request delivery's payload.
type PullRequestEvent struct {
	// Repo is the repository's path on the forge.
	Repo   string
	Number int
	// Action is ActionOpened, ActionReopened, ActionUpdated or ActionClosed.
	Action string
	// NewHead is true on ActionUpdated when the PR has a new head commit.
	NewHead bool
	// LabelsAdded and LabelsRemoved hold the names of the labels added to
	// and removed from the PR, on ActionUpdated.
	LabelsAdded   []string
	LabelsRemoved []string
	// Labels holds the names of the PR's labels.
	Labels  []string
	HeadRef string
	HeadSHA string
	// Author is the PR author's login.
	Author string
}

// PushEvent is a push delivery's payload.
type PushEvent struct {
	// Repo is the pushed repository's path on the forge.
	Repo string
	// Ref is the pushed ref, e.g. refs/heads/main.
	Ref string
	// DefaultBranch is the repository's default branch.
	DefaultBranch string
	// After is the SHA the ref points to after the push.
	After string
	// Deleted is true when the push deleted the ref.
	Deleted bool
}

// CommentEvent is a new comment on a pull request.
type CommentEvent struct {
	// Repo is the repository's path on the forge.
	Repo string
	// Number is the pull request's number.
	Number int
	// Body is the comment's text.
	Body string
	// Commenter is the comment author's login.
	Commenter string
	// Open is true when the pull request is open.
	Open bool
}
