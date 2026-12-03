package github_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/forge"
	forgegithub "github.com/badilhq/badil/internal/forge/github"
	"github.com/badilhq/badil/internal/github"
)

const (
	testWebhookSecret        = "secret"
	allowedInstallation      = 123
	allowedInstallationField = `"installation":{"id":123}`
)

// signedWebhook builds a delivery of eventType with payload, signed with
// testWebhookSecret.
func signedWebhook(eventType string, payload []byte) *http.Request {
	mac := hmac.New(sha256.New, []byte(testWebhookSecret))
	mac.Write(payload)
	req := httptest.NewRequest(http.MethodPost, "/webhooks/github", bytes.NewReader(payload))
	req.Header.Set("X-Github-Event", eventType)
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// webhookForge returns a forge validating deliveries with testWebhookSecret
// and accepting the installation allowedInstallation.
func webhookForge(t *testing.T) *forgegithub.Forge {
	t.Helper()
	app, err := github.NewAppFromTransport(nil, testWebhookSecret)
	if err != nil {
		t.Fatalf("NewAppFromTransport: %v", err)
	}
	f, err := forgegithub.New(nil, app, allowedInstallation, "https://github.com")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return f
}

// prPayload is a pull_request delivery of action on acme/backend-1#42, whose
// label field is label (none when empty).
func prPayload(action, label string) []byte {
	labelField := ""
	if label != "" {
		labelField = `"label":{"name":"` + label + `"},`
	}
	return []byte(`{"action":"` + action + `","number":42,` + labelField +
		`"pull_request":{"number":42,"labels":[{"name":"preview"},{"name":"bug"}],` +
		`"head":{"ref":"feature/add-pricing","sha":"0000000000000000000000000000000000000001"},` +
		`"user":{"login":"octocat"}},` +
		`"repository":{"name":"backend-1","full_name":"acme/backend-1","owner":{"login":"acme"}},` +
		`"sender":{"login":"someone-else"},` + allowedInstallationField + `}`)
}

// captureLogs sends the default logger's records, as text, to the returned
// buffer until t ends.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestParseEvent_PullRequestTranslation(t *testing.T) {
	f := webhookForge(t)
	base := forge.PullRequestEvent{
		Repo:    "acme/backend-1",
		Number:  42,
		Labels:  []string{"preview", "bug"},
		HeadRef: "feature/add-pricing",
		HeadSHA: "0000000000000000000000000000000000000001",
		Author:  "octocat",
	}
	with := func(edit func(*forge.PullRequestEvent)) forge.PullRequestEvent {
		e := base
		edit(&e)
		return e
	}
	for _, tc := range []struct {
		action, label string
		want          forge.PullRequestEvent
	}{
		{"opened", "", with(func(e *forge.PullRequestEvent) { e.Action = forge.ActionOpened })},
		{"reopened", "", with(func(e *forge.PullRequestEvent) { e.Action = forge.ActionReopened })},
		{"synchronize", "", with(func(e *forge.PullRequestEvent) {
			e.Action, e.NewHead = forge.ActionUpdated, true
		})},
		{"labeled", "preview", with(func(e *forge.PullRequestEvent) {
			e.Action, e.LabelsAdded = forge.ActionUpdated, []string{"preview"}
		})},
		{"unlabeled", "preview:a", with(func(e *forge.PullRequestEvent) {
			e.Action, e.LabelsRemoved = forge.ActionUpdated, []string{"preview:a"}
		})},
		{"closed", "", with(func(e *forge.PullRequestEvent) { e.Action = forge.ActionClosed })},
	} {
		t.Run(tc.action, func(t *testing.T) {
			event, err := f.ParseWebhook(signedWebhook("pull_request", prPayload(tc.action, tc.label)))
			if err != nil {
				t.Fatalf("ParseWebhook() error = %v", err)
			}
			want := forge.Event{Name: forge.EventPullRequest, Kind: forge.KindPullRequest, PullRequest: tc.want}
			if !reflect.DeepEqual(event, want) {
				t.Fatalf("event = %+v, want %+v", event, want)
			}
		})
	}

	t.Run("any other action", func(t *testing.T) {
		logs := captureLogs(t)
		event, err := f.ParseWebhook(signedWebhook("pull_request", prPayload("edited", "")))
		if err != nil {
			t.Fatalf("ParseWebhook() error = %v", err)
		}
		if want := (forge.Event{Name: forge.EventPullRequest, Kind: forge.KindOther}); !reflect.DeepEqual(event, want) {
			t.Fatalf("event = %+v, want %+v", event, want)
		}
		want := `level=INFO msg="webhook pull_request ignored" action=edited repo=acme/backend-1 pr_number=42` + "\n"
		if !strings.HasSuffix(logs.String(), want) || strings.Count(logs.String(), "\n") != 1 {
			t.Errorf("logs = %q, want one line ending %q", logs.String(), want)
		}
	})
}

func TestParseEvent(t *testing.T) {
	f := webhookForge(t)

	t.Run("push payload fields", func(t *testing.T) {
		payload := []byte(`{"ref":"refs/heads/main","before":"0000000000000000000000000000000000000003",` +
			`"after":"0000000000000000000000000000000000000002","deleted":true,` +
			`"repository":{"name":"backend-1","full_name":"acme/backend-1","default_branch":"main",` +
			`"master_branch":"legacy"},` + allowedInstallationField + `}`)
		event, err := f.ParseWebhook(signedWebhook("push", payload))
		if err != nil {
			t.Fatalf("ParseWebhook() error = %v", err)
		}
		want := forge.Event{
			Name: forge.EventPush,
			Kind: forge.KindPush,
			Push: forge.PushEvent{
				Repo:          "acme/backend-1",
				Ref:           "refs/heads/main",
				DefaultBranch: "main",
				After:         "0000000000000000000000000000000000000002",
				Deleted:       true,
			},
		}
		if !reflect.DeepEqual(event, want) {
			t.Fatalf("event = %+v, want %+v", event, want)
		}
	})

	const onPR = `"issue":{"number":42,"state":"open",` +
		`"pull_request":{"url":"https://api.github.com/repos/acme/backend-1/pulls/42"}}`
	for _, tc := range []struct {
		name, action, issue string
		want                forge.Event
	}{
		{
			name: "created on a pull request", action: "created", issue: onPR,
			want: forge.Event{Name: forge.EventComment, Kind: forge.KindComment, Comment: forge.CommentEvent{
				Repo: "acme/backend-1", Number: 42, Body: "/preview redeploy", Commenter: "octocat", Open: true,
			}},
		},
		{
			name: "created on an issue", action: "created", issue: `"issue":{"number":7,"state":"open"}`,
			want: forge.Event{Name: forge.EventComment, Kind: forge.KindOther},
		},
		{
			name: "edited on a pull request", action: "edited", issue: onPR,
			want: forge.Event{Name: forge.EventComment, Kind: forge.KindOther},
		},
		{
			name: "deleted on a pull request", action: "deleted", issue: onPR,
			want: forge.Event{Name: forge.EventComment, Kind: forge.KindOther},
		},
	} {
		t.Run("issue_comment "+tc.name, func(t *testing.T) {
			payload := []byte(`{"action":"` + tc.action + `",` + tc.issue + `,` +
				`"comment":{"body":"/preview redeploy","user":{"login":"octocat"}},` +
				`"repository":{"name":"backend-1","full_name":"acme/backend-1","owner":{"login":"acme"}},` +
				`"sender":{"login":"octocat"},` + allowedInstallationField + `}`)
			event, err := f.ParseWebhook(signedWebhook("issue_comment", payload))
			if err != nil {
				t.Fatalf("ParseWebhook() error = %v", err)
			}
			if !reflect.DeepEqual(event, tc.want) {
				t.Fatalf("event = %+v, want %+v", event, tc.want)
			}
		})
	}
}

func TestParseEvent_Names(t *testing.T) {
	f := webhookForge(t)
	for _, tc := range []struct {
		eventType, payload, want string
	}{
		{"ping", `{"zen":"x"}`, forge.EventOther},
		{"installation", `{"action":"created",` + allowedInstallationField + `}`, forge.EventOther},
		{"installation_repositories", `{"action":"added",` + allowedInstallationField + `}`, forge.EventOther},
		{"discussion", `{"action":"created",` + allowedInstallationField + `}`, forge.EventOther},
		{"pull_request", string(prPayload("edited", "")), forge.EventPullRequest},
		{"push", `{"ref":"refs/heads/main",` + allowedInstallationField + `}`, forge.EventPush},
		{"issue_comment", `{"action":"edited",` + allowedInstallationField + `}`, forge.EventComment},
	} {
		t.Run(tc.eventType, func(t *testing.T) {
			event, err := f.ParseWebhook(signedWebhook(tc.eventType, []byte(tc.payload)))
			if err != nil {
				t.Fatalf("ParseWebhook() error = %v", err)
			}
			if event.Name != tc.want {
				t.Errorf("Name = %q, want %q", event.Name, tc.want)
			}
		})
	}
}
