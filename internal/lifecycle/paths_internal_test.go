package lifecycle

import (
	"strconv"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/preview"
)

// parseNestedPR is the pull request URL rule of a forge on
// https://gitlab.example.com whose repositories are paths of any depth:
// <path>/-/merge_requests/<n>, the path returned as written.
func parseNestedPR(u string) (string, int, bool) {
	rest, ok := strings.CutPrefix(u, "https://gitlab.example.com/")
	if !ok {
		return "", 0, false
	}
	path, n, ok := strings.Cut(rest, "/-/merge_requests/")
	number, err := strconv.Atoi(n)
	if !ok || err != nil || strings.Count(path, "/") < 1 {
		return "", 0, false
	}
	return path, number, true
}

// nestedPin is service pinned by the merge request prURL.
func nestedPin(service, prURL string) preview.ServiceEntry {
	return preview.ServiceEntry{Name: service, CommitSha: "abc", Metadata: &preview.Metadata{PRURL: prURL}}
}

func TestHeldBy_NestedPath(t *testing.T) {
	const (
		self    = "https://gitlab.example.com/acme/platform/backend-1/-/merge_requests/42"
		sibling = "https://gitlab.example.com/acme/platform/backend-2/-/merge_requests/42"
	)
	target := Target{Slug: "demo", Repo: "Acme/Platform/Backend-1", Number: 42}
	cases := []struct {
		name       string
		vals       preview.Values
		wantHeld   bool
		wantHolder string
	}{
		{
			name: "pinned by itself, path differs only by case",
			vals: preview.Values{Services: []preview.ServiceEntry{nestedPin("api", self)}},
		},
		{
			name:       "same number in a sibling project",
			vals:       preview.Values{Services: []preview.ServiceEntry{nestedPin("api", sibling)}},
			wantHeld:   true,
			wantHolder: sibling,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service, holder, held := heldBy(parseNestedPR, &tc.vals, []string{"api"}, target)
			if held != tc.wantHeld || holder != tc.wantHolder || (held && service != "api") {
				t.Errorf("heldBy = %q, %q, %v; want api, %q, %v", service, holder, held, tc.wantHolder, tc.wantHeld)
			}
		})
	}
}

func TestPinnedPRs_NestedPath(t *testing.T) {
	vals := preview.Values{Services: []preview.ServiceEntry{
		nestedPin("api", "https://gitlab.example.com/Acme/Platform/backend-1/-/merge_requests/42"),
		nestedPin("web", "https://gitlab.example.com/acme/platform/backend-1/-/merge_requests/42"),
		nestedPin("worker", "https://gitlab.example.com/acme/platform/backend-2/-/merge_requests/42"),
	}}
	got := pinnedPRs(parseNestedPR, "demo", vals)
	want := []Target{
		{Slug: "demo", Repo: "Acme/Platform/backend-1", Number: 42},
		{Slug: "demo", Repo: "acme/platform/backend-2", Number: 42},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("pinnedPRs = %+v, want %+v", got, want)
	}
}
