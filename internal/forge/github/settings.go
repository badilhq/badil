package github

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/badilhq/badil/internal/baseurl"
)

// DefaultWebURL is GITHUB_URL when it is unset.
const DefaultWebURL = "https://github.com"

// githubComOIDCIssuer is the issuer of the GitHub Actions ID tokens of
// github.com.
const githubComOIDCIssuer = "https://token.actions.githubusercontent.com"

// DefaultAPIURL is the API base of GITHUB_API_URL when it is unset, the one
// go-github and ghinstallation default to.
const DefaultAPIURL = "https://api.github.com/"

// Settings are the GitHub forge's settings, read from the GITHUB_* variables
// by LoadSettings.
type Settings struct {
	// AppID is the GitHub App's ID (GITHUB_APP_ID).
	AppID int64
	// PrivateKey is the GitHub App's PEM private key
	// (GITHUB_PRIVATE_KEY_PATH or GITHUB_PRIVATE_KEY).
	PrivateKey []byte
	// WebhookSecret signs the webhook deliveries (GITHUB_WEBHOOK_SECRET).
	WebhookSecret string
	// InstallationID is the App's installation badil acts as and accepts
	// deliveries from (GITHUB_INSTALLATION_ID).
	InstallationID int64
	// WebURL is the web base of the GitHub host (GITHUB_URL), the canonical
	// base ParseWebURL returns.
	WebURL string
	// APIURL is the API base of the GitHub host (GITHUB_API_URL).
	APIURL string
	// OIDCAudience is the audience the GitHub Actions ID tokens badil
	// accepts must carry (GITHUB_OIDC_AUDIENCE), matched exactly. Empty turns
	// the caller identity off.
	OIDCAudience string
	// OIDCDeploy lets a verified GitHub Actions job deploy
	// (GITHUB_OIDC_DEPLOY).
	OIDCDeploy bool
	// OIDCIssuer is the issuer of the GitHub Actions ID tokens, derived from
	// WebURL by OIDCIssuer. NewFromSettings takes it as given.
	OIDCIssuer string
}

// LoadSettings reads and validates the GITHUB_* variables, in this order:
// GITHUB_APP_ID, the private key (loadPrivateKey), GITHUB_WEBHOOK_SECRET and
// GITHUB_INSTALLATION_ID, all required, then GITHUB_URL and GITHUB_API_URL
// (loadURLs), then GITHUB_OIDC_AUDIENCE and GITHUB_OIDC_DEPLOY (loadOIDC).
// The first failure is returned. The OIDC issuer is derived from GITHUB_URL
// (OIDCIssuer).
func LoadSettings() (Settings, error) {
	appID, err := requireEnvInt64("GITHUB_APP_ID")
	if err != nil {
		return Settings{}, err
	}
	privateKey, err := loadPrivateKey()
	if err != nil {
		return Settings{}, err
	}
	webhookSecret, err := requireEnv("GITHUB_WEBHOOK_SECRET")
	if err != nil {
		return Settings{}, err
	}
	installationID, err := requireEnvInt64("GITHUB_INSTALLATION_ID")
	if err != nil {
		return Settings{}, err
	}
	webURL, apiURL, err := loadURLs()
	if err != nil {
		return Settings{}, err
	}
	audience, deploy, err := loadOIDC()
	if err != nil {
		return Settings{}, err
	}
	return Settings{
		AppID:          appID,
		PrivateKey:     privateKey,
		WebhookSecret:  webhookSecret,
		InstallationID: installationID,
		WebURL:         webURL,
		APIURL:         apiURL,
		OIDCAudience:   audience,
		OIDCDeploy:     deploy,
		OIDCIssuer:     OIDCIssuer(webURL),
	}, nil
}

// loadOIDC reads GITHUB_OIDC_AUDIENCE, any string, empty when unset, and
// GITHUB_OIDC_DEPLOY, a strconv.ParseBool boolean, false when unset or
// empty. GITHUB_OIDC_DEPLOY true needs GITHUB_OIDC_AUDIENCE.
func loadOIDC() (string, bool, error) {
	audience := os.Getenv("GITHUB_OIDC_AUDIENCE")
	deploy := false
	if raw := os.Getenv("GITHUB_OIDC_DEPLOY"); raw != "" {
		var err error
		if deploy, err = strconv.ParseBool(raw); err != nil {
			return "", false, fmt.Errorf("GITHUB_OIDC_DEPLOY must be a boolean: %w", err)
		}
	}
	if deploy && audience == "" {
		return "", false, errors.New("GITHUB_OIDC_DEPLOY requires GITHUB_OIDC_AUDIENCE")
	}
	return audience, deploy, nil
}

// OIDCIssuer returns the issuer of the GitHub Actions ID tokens of the
// GitHub host webURL, a canonical base ParseWebURL returns:
// https://token.actions.githubusercontent.com for https://github.com,
// https://token.actions.<sub>.ghe.com for https://<sub>.ghe.com (GHE.com,
// best effort: taken from GitHub's docs, not tested on a real tenant), else
// <webURL>/_services/token, GitHub Enterprise Server's.
func OIDCIssuer(webURL string) string {
	if webURL == DefaultWebURL {
		return githubComOIDCIssuer
	}
	if host, ok := strings.CutPrefix(webURL, "https://"); ok {
		if sub, isGHE := strings.CutSuffix(host, ".ghe.com"); isGHE && sub != "" && !strings.ContainsAny(sub, ".:/") {
			return "https://token.actions." + host
		}
	}
	return webURL + "/_services/token"
}

// loadPrivateKey reads the GitHub App PEM from GITHUB_PRIVATE_KEY_PATH or,
// falling back, from inline GITHUB_PRIVATE_KEY.
func loadPrivateKey() ([]byte, error) {
	if path := os.Getenv("GITHUB_PRIVATE_KEY_PATH"); path != "" {
		data, err := os.ReadFile(path) //nolint:gosec // path from trusted env var
		if err != nil {
			return nil, fmt.Errorf("reading private key file: %w", err)
		}
		return data, nil
	}
	if raw := os.Getenv("GITHUB_PRIVATE_KEY"); raw != "" {
		return []byte(raw), nil
	}
	return nil, errors.New("GITHUB_PRIVATE_KEY or GITHUB_PRIVATE_KEY_PATH is required")
}

// loadURLs reads and validates GITHUB_URL (ParseWebURL, default
// DefaultWebURL) and GITHUB_API_URL (ValidateAPIURL, default DefaultAPIURL);
// unset or empty means the default. It returns the web base as the canonical
// base ParseWebURL returns, and the API base as set.
func loadURLs() (string, string, error) {
	webURL := DefaultWebURL
	if raw := os.Getenv("GITHUB_URL"); raw != "" {
		var err error
		if webURL, err = ParseWebURL(raw); err != nil {
			return "", "", fmt.Errorf("GITHUB_URL %w", err)
		}
	}
	apiURL := DefaultAPIURL
	if raw := os.Getenv("GITHUB_API_URL"); raw != "" {
		if err := ValidateAPIURL(raw); err != nil {
			return "", "", fmt.Errorf("GITHUB_API_URL %w", err)
		}
		apiURL = raw
	}
	return webURL, apiURL, nil
}

func requireEnv(key string) (string, error) {
	v := os.Getenv(key)
	if v == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	return v, nil
}

func requireEnvInt64(key string) (int64, error) {
	s, err := requireEnv(key)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return v, nil
}

// ParseWebURL validates raw as a GITHUB_URL: an https or http URL with a
// host, no user info, query or fragment, and no path other than "/". It
// returns the canonical base: scheme and host lowercased, the scheme's
// default port (443, 80) dropped and no trailing "/", the form of the URLs
// the host itself writes, which the case-sensitive PR URL rule compares
// against. Its error reads after the setting's name.
func ParseWebURL(raw string) (string, error) {
	u, err := baseurl.ParseBaseURL(raw)
	if err != nil {
		return "", err
	}
	if u.Path != "" && u.Path != "/" || u.RawPath != "" {
		return "", fmt.Errorf("must not have a path, got %q", u.EscapedPath())
	}
	host := strings.ToLower(u.Host)
	if port := u.Port(); port == "" || port == defaultPort(u.Scheme) {
		host = strings.TrimSuffix(strings.TrimSuffix(host, port), ":")
	}
	return u.Scheme + "://" + host, nil
}

// defaultPort returns the port ParseWebURL drops for scheme, "" for none.
func defaultPort(scheme string) string {
	switch scheme {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

// ValidateAPIURL validates raw as a GITHUB_API_URL: an https or http URL with
// a host, no user info, query or fragment, and any path. Its error reads after
// the setting's name.
func ValidateAPIURL(raw string) error {
	_, err := baseurl.ParseBaseURL(raw)
	return err
}
