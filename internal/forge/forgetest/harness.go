// Package forgetest is the conformance suite of the forge port: Run checks
// that a forge adapter's forge.Provider behaves as badil expects, against a
// forge that the adapter's Harness arranges. A forge adapter must pass it.
package forgetest

import (
	"context"
	"errors"
	"net/http"

	"github.com/badilhq/badil/internal/forge"
)

// ErrNotSupported is returned, wrapped or not, by a Harness action the forge
// cannot express. Run skips only the subtest that needs the action, with
// the error in the test log.
var ErrNotSupported = errors.New("forgetest: arrangement not supported")

// Role is a login's access to the harness repository, as SetPermission
// arranges it.
type Role string

// Roles a harness arranges.
const (
	// RoleWrite is write access: the login may push.
	RoleWrite Role = "write"
	// RoleRead is read access only.
	RoleRead Role = "read"
	// RoleUnknown is a login the forge does not know.
	RoleUnknown Role = "unknown"
)

// NewPullRequest is a pull request the harness opens on its repository.
type NewPullRequest struct {
	// HeadRef is the head branch.
	HeadRef string
	// Author is the login that opens the pull request.
	Author string
	// Labels are the labels the pull request is opened with.
	Labels []string
	// Fork is true for a pull request from a fork of the repository.
	Fork bool
	// Files are the files the pull request changes; PreviousFilename set is
	// a rename.
	Files []forge.ChangedFile
}

// Opened is a pull request the harness opened: its number, its head commit
// and the webhook delivery the forge sent for it.
type Opened struct {
	Number   int
	HeadSHA  string
	Delivery *http.Request
}

// Pushed is a push the harness made: the SHA the ref points to after it and
// the webhook delivery the forge sent for it.
type Pushed struct {
	SHA      string
	Delivery *http.Request
}

// Credential is a caller credential the harness mints for its repository:
// a credential of a CI job of Repo run by Actor. WrongAudience mints one for
// another audience, Expired one that has expired and StaleRepoID one whose
// repository ID is the forge's current ID of Repo plus 1.
type Credential struct {
	Actor         string
	WrongAudience bool
	Expired       bool
	StaleRepoID   bool
}

// Harness is a forge adapter's side of the suite: the provider under test,
// the repository it controls and the actions that arrange state on the
// forge. Each action that makes the forge send a webhook returns that
// delivery, as the forge sent it, for the suite to pass to ParseWebhook.
// An action the forge cannot express returns ErrNotSupported.
type Harness interface {
	// Provider returns the forge.Provider under test.
	Provider() forge.Provider
	// Repo returns the path on the forge of the repository the harness
	// controls.
	Repo() string
	// RepoURL returns the git URL of Repo as a catalog writes it.
	RepoURL() string
	// DefaultBranch returns the name of Repo's default branch, e.g. main.
	DefaultBranch() string
	// OpenPullRequest opens pr on Repo.
	OpenPullRequest(ctx context.Context, pr NewPullRequest) (Opened, error)
	// PushPullRequest pushes a new head commit to pull request number.
	PushPullRequest(ctx context.Context, number int) (Pushed, error)
	// AddLabel adds label to pull request number as sender.
	AddLabel(ctx context.Context, number int, label, sender string) (*http.Request, error)
	// RemoveLabel removes label from pull request number.
	RemoveLabel(ctx context.Context, number int, label string) (*http.Request, error)
	// ClosePullRequest closes pull request number without merging it.
	ClosePullRequest(ctx context.Context, number int) (*http.Request, error)
	// ReopenPullRequest reopens the closed pull request number.
	ReopenPullRequest(ctx context.Context, number int) (*http.Request, error)
	// Comment posts body as a new comment by user on pull request number.
	Comment(ctx context.Context, number int, user, body string) (*http.Request, error)
	// PushRepository pushes to ref of Repo, or deletes ref when deleted is
	// true.
	PushRepository(ctx context.Context, ref string, deleted bool) (Pushed, error)
	// SetPermission gives login role on Repo. It sends no webhook.
	SetPermission(ctx context.Context, login string, role Role) error
	// BadilComments returns the bodies of the comments the provider posted
	// on pull request number, oldest first. It sends no webhook.
	BadilComments(ctx context.Context, number int) ([]string, error)
	// BadSignature returns a webhook delivery of the forge whose signature
	// is wrong.
	BadSignature(ctx context.Context) (*http.Request, error)
	// MintCredential mints c, a caller credential for Repo. A harness whose
	// forge has no caller identity returns ErrNotSupported.
	MintCredential(ctx context.Context, c Credential) (string, error)
	// StopIssuer makes the issuer of the caller credentials unreachable for
	// the rest of the subtest.
	StopIssuer(ctx context.Context) error
}
