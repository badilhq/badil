package github_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/forge/github"
)

// setSettingsEnv sets vars, and unsets the GITHUB_* variables they leave
// out, for the length of t.
func setSettingsEnv(t *testing.T, vars map[string]string) {
	t.Helper()
	for _, k := range []string{
		"GITHUB_APP_ID", "GITHUB_PRIVATE_KEY_PATH", "GITHUB_PRIVATE_KEY", "GITHUB_WEBHOOK_SECRET",
		"GITHUB_INSTALLATION_ID", "GITHUB_URL", "GITHUB_API_URL", "GITHUB_OIDC_AUDIENCE", "GITHUB_OIDC_DEPLOY",
	} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range vars {
		t.Setenv(k, v)
	}
}

// validSettingsEnv returns every required GITHUB_* variable, set.
func validSettingsEnv() map[string]string {
	return map[string]string{
		"GITHUB_APP_ID":          "12345",
		"GITHUB_PRIVATE_KEY":     "fake-pem-key",
		"GITHUB_WEBHOOK_SECRET":  "secret",
		"GITHUB_INSTALLATION_ID": "67890",
	}
}

func TestLoadSettings_Valid(t *testing.T) {
	setSettingsEnv(t, validSettingsEnv())

	s, err := github.LoadSettings()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := github.Settings{
		AppID:          12345,
		PrivateKey:     []byte("fake-pem-key"),
		WebhookSecret:  "secret",
		InstallationID: 67890,
		WebURL:         "https://github.com",
		APIURL:         "https://api.github.com/",
	}
	if s.AppID != want.AppID || string(s.PrivateKey) != string(want.PrivateKey) ||
		s.WebhookSecret != want.WebhookSecret || s.InstallationID != want.InstallationID ||
		s.WebURL != want.WebURL || s.APIURL != want.APIURL || s.OIDCAudience != "" || s.OIDCDeploy ||
		s.OIDCIssuer != "https://token.actions.githubusercontent.com" {
		t.Errorf("settings = %+v, want %+v", s, want)
	}
}

// TestLoadSettings_Errors checks each variable's error on its own, with
// every other required variable set.
func TestLoadSettings_Errors(t *testing.T) {
	cases := []struct {
		name, key, value string
		unset            bool
		want             string
	}{
		{name: "missing app id", key: "GITHUB_APP_ID", unset: true, want: "GITHUB_APP_ID is required"},
		{
			name: "invalid app id", key: "GITHUB_APP_ID", value: "not-a-number",
			want: `GITHUB_APP_ID must be an integer: strconv.ParseInt: parsing "not-a-number": invalid syntax`,
		},
		{
			name: "missing private key", key: "GITHUB_PRIVATE_KEY", unset: true,
			want: "GITHUB_PRIVATE_KEY or GITHUB_PRIVATE_KEY_PATH is required",
		},
		{
			name: "missing webhook secret", key: "GITHUB_WEBHOOK_SECRET", unset: true,
			want: "GITHUB_WEBHOOK_SECRET is required",
		},
		{
			name: "missing installation id", key: "GITHUB_INSTALLATION_ID", unset: true,
			want: "GITHUB_INSTALLATION_ID is required",
		},
		{
			name: "invalid installation id", key: "GITHUB_INSTALLATION_ID", value: "not-a-number",
			want: `GITHUB_INSTALLATION_ID must be an integer: strconv.ParseInt: parsing "not-a-number": invalid syntax`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := validSettingsEnv()
			if tc.unset {
				delete(env, tc.key)
			} else {
				env[tc.key] = tc.value
			}
			setSettingsEnv(t, env)
			_, err := github.LoadSettings()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLoadSettings_PrivateKeyPathTakesPrecedence(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(keyFile, []byte("file-key"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := validSettingsEnv()
	env["GITHUB_PRIVATE_KEY_PATH"] = keyFile
	env["GITHUB_PRIVATE_KEY"] = "inline-key"
	setSettingsEnv(t, env)

	s, err := github.LoadSettings()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(s.PrivateKey) != "file-key" {
		t.Errorf("PrivateKey = %q, want %q (file should take precedence)", s.PrivateKey, "file-key")
	}
}

func TestLoadSettings_UnreadablePrivateKeyPath(t *testing.T) {
	env := validSettingsEnv()
	env["GITHUB_PRIVATE_KEY_PATH"] = filepath.Join(t.TempDir(), "missing.pem")
	setSettingsEnv(t, env)

	_, err := github.LoadSettings()
	if err == nil || !strings.HasPrefix(err.Error(), "reading private key file: ") {
		t.Fatalf("err = %v, want one starting with %q", err, "reading private key file: ")
	}
}

func TestLoadSettings_URLs(t *testing.T) {
	cases := []struct {
		name, webURL, apiURL string
		wantWeb, wantAPI     string
	}{
		{name: "defaults", wantWeb: "https://github.com", wantAPI: "https://api.github.com/"},
		{
			name: "gitea", webURL: "http://gitea.local:3000", apiURL: "http://gitea.local:3000/api/v1/",
			wantWeb: "http://gitea.local:3000", wantAPI: "http://gitea.local:3000/api/v1/",
		},
		{
			name: "trailing slash", webURL: "https://ghe.example.com/", apiURL: "https://ghe.example.com",
			wantWeb: "https://ghe.example.com", wantAPI: "https://ghe.example.com",
		},
		{
			name: "uppercase scheme", webURL: "HTTPS://github.com",
			wantWeb: "https://github.com", wantAPI: "https://api.github.com/",
		},
		{
			name: "mixed-case host", webURL: "https://GHE.Example.com/",
			wantWeb: "https://ghe.example.com", wantAPI: "https://api.github.com/",
		},
		{
			name: "https default port", webURL: "https://ghe.example.com:443",
			wantWeb: "https://ghe.example.com", wantAPI: "https://api.github.com/",
		},
		{
			name: "http default port", webURL: "http://gitea.local:80/",
			wantWeb: "http://gitea.local", wantAPI: "https://api.github.com/",
		},
		{
			name: "other port kept", webURL: "https://ghe.example.com:80",
			wantWeb: "https://ghe.example.com:80", wantAPI: "https://api.github.com/",
		},
		{
			name: "empty port", webURL: "https://ghe.example.com:",
			wantWeb: "https://ghe.example.com", wantAPI: "https://api.github.com/",
		},
		{
			name: "ipv6 default port", webURL: "https://[::1]:443",
			wantWeb: "https://[::1]", wantAPI: "https://api.github.com/",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := validSettingsEnv()
			env["GITHUB_URL"] = tc.webURL
			env["GITHUB_API_URL"] = tc.apiURL
			setSettingsEnv(t, env)
			s, err := github.LoadSettings()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if s.WebURL != tc.wantWeb || s.APIURL != tc.wantAPI {
				t.Errorf("WebURL, APIURL = %q, %q; want %q, %q", s.WebURL, s.APIURL, tc.wantWeb, tc.wantAPI)
			}
		})
	}
}

func TestLoadSettings_InvalidURLs(t *testing.T) {
	cases := []struct {
		key, value, want string
	}{
		{"GITHUB_URL", "https://ghe.example.com/github", `GITHUB_URL must not have a path, got "/github"`},
		{"GITHUB_URL", "https://ghe.example.com//", `GITHUB_URL must not have a path, got "//"`},
		{"GITHUB_URL", "https://user:s3cret@ghe.example.com", "GITHUB_URL must not contain user info"},
		{"GITHUB_URL", "https://ghe.example.com?x=1", "GITHUB_URL must not have a query"},
		{"GITHUB_URL", "https://ghe.example.com?", "GITHUB_URL must not have a query"},
		{"GITHUB_URL", "https://ghe.example.com#f", "GITHUB_URL must not have a fragment"},
		{"GITHUB_URL", "ssh://ghe.example.com", `GITHUB_URL must be an https or http URL, got scheme "ssh"`},
		{"GITHUB_URL", "ghe.example.com", `GITHUB_URL must be an https or http URL, got scheme ""`},
		{"GITHUB_URL", "https://", "GITHUB_URL must have a host"},
		{"GITHUB_URL", "https://ghe.example.com/%zz", `GITHUB_URL must be a URL: invalid URL escape "%zz"`},
		{"GITHUB_API_URL", "https://user@ghe.example.com/api/v3/", "GITHUB_API_URL must not contain user info"},
		{"GITHUB_API_URL", "https://ghe.example.com/api/v3/?x=1", "GITHUB_API_URL must not have a query"},
		{"GITHUB_API_URL", "https://ghe.example.com/api/v3/#f", "GITHUB_API_URL must not have a fragment"},
		{
			"GITHUB_API_URL", "ftp://ghe.example.com/api/v3/",
			`GITHUB_API_URL must be an https or http URL, got scheme "ftp"`,
		},
		{"GITHUB_API_URL", "http:///api/v3/", "GITHUB_API_URL must have a host"},
	}
	for _, tc := range cases {
		t.Run(tc.key+" "+tc.value, func(t *testing.T) {
			env := validSettingsEnv()
			env[tc.key] = tc.value
			setSettingsEnv(t, env)
			_, err := github.LoadSettings()
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// oidcSettingsEnv returns every required GITHUB_* variable, with
// GITHUB_OIDC_AUDIENCE and GITHUB_OIDC_DEPLOY set to audience and deploy
// when not empty.
func oidcSettingsEnv(audience, deploy string) map[string]string {
	env := validSettingsEnv()
	if audience != "" {
		env["GITHUB_OIDC_AUDIENCE"] = audience
	}
	if deploy != "" {
		env["GITHUB_OIDC_DEPLOY"] = deploy
	}
	return env
}

// TestLoadSettings_OIDC checks GITHUB_OIDC_AUDIENCE and GITHUB_OIDC_DEPLOY:
// their defaults and their parsing.
func TestLoadSettings_OIDC(t *testing.T) {
	cases := []struct {
		name, audience, deploy string
		wantAudience           string
		wantDeploy             bool
	}{
		{name: "unset"},
		{name: "audience only", audience: "https://badil.example.com", wantAudience: "https://badil.example.com"},
		{name: "deploy true", audience: "badil", deploy: "true", wantAudience: "badil", wantDeploy: true},
		{name: "deploy 1", audience: "badil", deploy: "1", wantAudience: "badil", wantDeploy: true},
		{name: "deploy false", audience: "badil", deploy: "false", wantAudience: "badil"},
		{name: "deploy false without audience", deploy: "false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setSettingsEnv(t, oidcSettingsEnv(tc.audience, tc.deploy))
			s, err := github.LoadSettings()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if s.OIDCAudience != tc.wantAudience || s.OIDCDeploy != tc.wantDeploy {
				t.Errorf("OIDCAudience, OIDCDeploy = %q, %v; want %q, %v",
					s.OIDCAudience, s.OIDCDeploy, tc.wantAudience, tc.wantDeploy)
			}
		})
	}
}

// TestLoadSettings_OIDCErrors checks the start errors of GITHUB_OIDC_DEPLOY.
func TestLoadSettings_OIDCErrors(t *testing.T) {
	cases := []struct{ name, audience, deploy, want string }{
		{
			"deploy not a boolean", "badil", "yes",
			`GITHUB_OIDC_DEPLOY must be a boolean: strconv.ParseBool: parsing "yes": invalid syntax`,
		},
		{"deploy without audience", "", "true", "GITHUB_OIDC_DEPLOY requires GITHUB_OIDC_AUDIENCE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setSettingsEnv(t, oidcSettingsEnv(tc.audience, tc.deploy))
			if _, err := github.LoadSettings(); err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestLoadSettings_OIDCIssuer checks the issuer derived from GITHUB_URL.
func TestLoadSettings_OIDCIssuer(t *testing.T) {
	cases := []struct{ webURL, want string }{
		{"", "https://token.actions.githubusercontent.com"},
		{"https://GitHub.com/", "https://token.actions.githubusercontent.com"},
		{"https://github.com:443", "https://token.actions.githubusercontent.com"},
		{"https://ghe.example.com", "https://ghe.example.com/_services/token"},
		{"https://GHE.example.com:8443/", "https://ghe.example.com:8443/_services/token"},
		{"http://ghe.local:80", "http://ghe.local/_services/token"},
		{"https://Octocorp.GHE.com/", "https://token.actions.octocorp.ghe.com"},
		{"https://octocorp.ghe.com:8443", "https://octocorp.ghe.com:8443/_services/token"},
		{"https://a.b.ghe.com", "https://a.b.ghe.com/_services/token"},
		{"http://octocorp.ghe.com", "http://octocorp.ghe.com/_services/token"},
	}
	for _, tc := range cases {
		t.Run(tc.webURL, func(t *testing.T) {
			env := validSettingsEnv()
			env["GITHUB_URL"] = tc.webURL
			setSettingsEnv(t, env)
			s, err := github.LoadSettings()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if s.OIDCIssuer != tc.want {
				t.Errorf("OIDCIssuer = %q, want %q", s.OIDCIssuer, tc.want)
			}
		})
	}
}
