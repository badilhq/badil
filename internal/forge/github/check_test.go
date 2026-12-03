package github_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/fakegithub"
	"github.com/badilhq/badil/internal/forge/github"
)

// mockSettings returns the settings of the App 1 on mock, whose web base is
// webURL, acting as installation.
func mockSettings(t *testing.T, mock *httptest.Server, webURL string, installation int64) github.Settings {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return github.Settings{
		AppID:          1,
		PrivateKey:     pemKey,
		WebhookSecret:  "s",
		InstallationID: installation,
		WebURL:         webURL,
		APIURL:         mock.URL + "/api/v3/",
	}
}

// TestCheck checks Check against the fake GitHub, whose one installation is
// 1: installation 1 passes, installation 2 fails on its token.
func TestCheck(t *testing.T) {
	const webURL = "http://git.local:3000"
	mock := httptest.NewServer(fakegithub.New(fakegithub.Config{
		WebURL: webURL, WebhookURL: "http://127.0.0.1:1/webhooks/github", WebhookSecret: "s",
		InstallationID: 1, AppSlug: "badil-mock", BotUserID: 1,
	}).Handler())
	t.Cleanup(mock.Close)

	t.Run("installed", func(t *testing.T) {
		f, err := github.NewFromSettings(mockSettings(t, mock, webURL, 1))
		if err != nil {
			t.Fatalf("NewFromSettings: %v", err)
		}
		if got := f.Check(t.Context()); got != nil {
			t.Errorf("Check() on installation 1 = %v, want nil", got)
		}
	})
	t.Run("wrong installation", func(t *testing.T) {
		f, err := github.NewFromSettings(mockSettings(t, mock, webURL, 2))
		if err != nil {
			t.Fatalf("NewFromSettings: %v", err)
		}
		got := f.Check(t.Context())
		if got == nil || !strings.Contains(got.Error(), "installation 2 token") {
			t.Errorf("Check() on installation 2 = %v, want an error containing %q", got, "installation 2 token")
		}
	})
}
