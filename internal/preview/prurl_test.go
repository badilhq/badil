package preview_test

import (
	"testing"

	"github.com/badilhq/badil/internal/preview"
)

func TestMatchesPR_NestedPath(t *testing.T) {
	const prURL = "https://gitlab.example.com/Acme/Platform/backend-1/-/merge_requests/42"
	cases := []struct {
		name   string
		repo   string
		number int
		want   bool
	}{
		{name: "same path and number", repo: "Acme/Platform/backend-1", number: 42, want: true},
		{name: "path differs only by case", repo: "acme/platform/Backend-1", number: 42, want: true},
		{name: "another number", repo: "acme/platform/backend-1", number: 43},
		{name: "parent group", repo: "acme/platform", number: 42},
		{name: "another subgroup", repo: "acme/other/backend-1", number: 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := preview.MatchesPR(gitlab.ParsePRURL, prURL, tc.repo, tc.number); got != tc.want {
				t.Errorf("MatchesPR(%q, %q, %d) = %v, want %v", prURL, tc.repo, tc.number, got, tc.want)
			}
		})
	}
}
