package github

import (
	"context"
	"fmt"

	"github.com/badilhq/badil/internal/forge"
)

// Name is the GitHub forge's name: the FORGE value that selects it and the
// segment of its webhook route, /webhooks/github.
const Name = "github"

// defaultGitUsername is the basic-auth username of GITOPS_REPO_TOKEN when
// GITOPS_REPO_USERNAME is unset.
const defaultGitUsername = "x-access-token"

var _ forge.Provider = (*Forge)(nil)

// NewFromSettings returns the GitHub forge of s, without reading the
// environment or calling GitHub: the App of s, a client on the transport of
// the installation s.InstallationID on the App's API base (App.Client) and
// the repo and pull request URLs of s.WebURL, and, when s.OIDCAudience is
// set, the caller identity of the GitHub Actions ID tokens of s.OIDCIssuer,
// which contacts the issuer only when it first verifies a token.
func NewFromSettings(s Settings) (*Forge, error) {
	app, err := NewApp(AppConfig{
		AppID:         s.AppID,
		PrivateKey:    s.PrivateKey,
		WebhookSecret: s.WebhookSecret,
		APIURL:        s.APIURL,
	})
	if err != nil {
		return nil, fmt.Errorf("creating github app: %w", err)
	}
	f, err := New(app.Client(app.InstallationTransport(s.InstallationID)), app, s.InstallationID, s.WebURL)
	if err != nil {
		return nil, err
	}
	if s.OIDCAudience != "" {
		f.callers = newCallerVerifier(s, f.gh)
	}
	return f, nil
}

// Name returns Name.
func (*Forge) Name() string {
	return Name
}

// GitUsername returns x-access-token, the basic-auth username GitHub takes
// with a token.
func (*Forge) GitUsername() string {
	return defaultGitUsername
}

// CommitIdentity returns the App's bot as badil's commit identity
// (BotIdentity), read with the App JWT, the installation and the host of the
// forge's web URL.
func (f *Forge) CommitIdentity(ctx context.Context) (string, string, error) {
	id, err := BotIdentity(ctx, f.app.Client(f.app.AppsTransport()), f.gh, f.webURL)
	if err != nil {
		return "", "", err
	}
	return id.Name, id.Email, nil
}
