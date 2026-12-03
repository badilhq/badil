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

// MaxListedFiles is the most files a forge lists for a pull request: GitHub
// responses "include a maximum of 3000 files".
const MaxListedFiles = 3000

// Sentinel errors. Callers test them with errors.Is.
var (
	// ErrUnverified is a webhook delivery whose signature is missing or bad.
	ErrUnverified = errors.New("forge: webhook signature rejected")
	// ErrForbidden is a webhook delivery from an installation that is not
	// allowed.
	ErrForbidden = errors.New("forge: installation not allowed")
	// ErrNotFound is a pull request, or a comment target, that does not
	// exist.
	ErrNotFound = errors.New("forge: not found")
	// ErrUnauthorized is a request the forge refused for its credentials.
	ErrUnauthorized = errors.New("forge: unauthorized")
)

// Forge reads pull requests, upserts badil's comment on them and owns the
// forge's repo and pull request URL rules.
type Forge interface {
	// GetPullRequest reads repo#number, repo being the repository's path on
	// the forge. Lookup failures are returned as errors.
	GetPullRequest(ctx context.Context, repo string, number int) (*PullRequest, error)
	// ListChangedFiles lists the files repo#number changes, every page, at
	// most MaxListedFiles. A failure on any page is returned as an error.
	ListChangedFiles(ctx context.Context, repo string, number int) ([]ChangedFile, error)
	// ListOpenPullRequests lists the open pull requests of repo, every page.
	// Their ChangedFiles is 0: the listing does not return it. A failure on
	// any page is returned as an error.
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
	// ParseWebhook verifies, parses and checks a webhook delivery. A bad or
	// missing signature returns ErrUnverified and a zero Event. Otherwise the
	// Event has its Name, also with a parse error, or with ErrForbidden for a
	// delivery from an installation that is not allowed.
	ParseWebhook(r *http.Request) (Event, error)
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
	// ChangedFiles is the number of files the PR changes (changed_files).
	ChangedFiles int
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
	// KindIssueComment is an issue_comment delivery; Event.Comment is set.
	KindIssueComment
)

// Event is a webhook delivery.
type Event struct {
	// Name is the delivery's event, the event label of the webhook
	// deliveries metric: ping, installation, installation_repositories,
	// pull_request, push, issue_comment or other.
	Name string
	Kind Kind
	// PullRequest is set when Kind is KindPullRequest.
	PullRequest PullRequestEvent
	// Push is set when Kind is KindPush.
	Push PushEvent
	// Comment is set when Kind is KindIssueComment.
	Comment CommentEvent
}

// PullRequestEvent is a pull request delivery's payload.
type PullRequestEvent struct {
	// Repo is the repository's path on the forge.
	Repo   string
	Number int
	// Action is the webhook action (opened, labeled, ...).
	Action string
	// Label is the added or removed label, on labeled and unlabeled.
	Label string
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

// CommentEvent is an issue_comment delivery's payload.
type CommentEvent struct {
	// Repo is the repository's path on the forge.
	Repo string
	// Number is the issue's or pull request's number.
	Number int
	// Action is the webhook action (created, edited, deleted).
	Action string
	// Body is the comment's text.
	Body string
	// Commenter is the comment author's login.
	Commenter string
	// PullRequest is true when the comment is on a pull request.
	PullRequest bool
	// Open is true when the issue or pull request is open.
	Open bool
}
