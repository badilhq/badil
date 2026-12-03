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
}

// LoadSettings reads and validates the GITHUB_* variables, in this order:
// GITHUB_APP_ID, the private key (loadPrivateKey), GITHUB_WEBHOOK_SECRET and
// GITHUB_INSTALLATION_ID, all required, then GITHUB_URL and GITHUB_API_URL
// (loadURLs). The first failure is returned.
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
	return Settings{
		AppID:          appID,
		PrivateKey:     privateKey,
		WebhookSecret:  webhookSecret,
		InstallationID: installationID,
		WebURL:         webURL,
		APIURL:         apiURL,
	}, nil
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
