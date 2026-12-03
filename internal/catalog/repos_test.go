package catalog_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/badilhq/badil/internal/catalog"
)

// nestedCatalog has services on repositories of a forge whose paths have any
// depth, one written twice with another letter case, and one on another
// host.
const nestedCatalog = `services:
  api: {repo: https://gitlab.example.com/Acme/Platform/backend-1.git}
  worker: {repo: https://gitlab.example.com/acme/platform/BACKEND-1}
  front: {repo: https://gitlab.example.com/acme/front}
  deep: {repo: https://gitlab.example.com/acme/platform/team/deep.git}
  other: {repo: https://github.com/acme/other}
`

// parseNestedRepo is the repo URL rule of a forge on
// https://gitlab.example.com whose repository paths have two or more
// segments: the path as written, without a trailing ".git".
func parseNestedRepo(u string) (string, bool) {
	path, ok := strings.CutPrefix(u, "https://gitlab.example.com/")
	if !ok {
		return "", false
	}
	path = strings.TrimSuffix(path, ".git")
	if strings.Count(path, "/") < 1 {
		return "", false
	}
	return path, true
}

func TestServicesForRepo_NestedPath(t *testing.T) {
	cat, err := catalog.Parse([]byte(nestedCatalog))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	tests := []struct {
		repo string
		want []string
	}{
		{"acme/platform/backend-1", []string{"api", "worker"}},
		{"ACME/Platform/Backend-1", []string{"api", "worker"}},
		{"acme/platform/team/deep", []string{"deep"}},
		{"acme/front", []string{"front"}},
		{"acme/platform", nil},
		{"acme/other", nil},
	}
	for _, tt := range tests {
		t.Run(tt.repo, func(t *testing.T) {
			if got := cat.ServicesForRepo(parseNestedRepo, tt.repo); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ServicesForRepo(%q) = %v, want %v", tt.repo, got, tt.want)
			}
		})
	}
}

func TestRepos_NestedPath(t *testing.T) {
	cat, err := catalog.Parse([]byte(nestedCatalog))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []string{"Acme/Platform/backend-1", "acme/front", "acme/platform/team/deep"}
	if got := cat.Repos(parseNestedRepo); !reflect.DeepEqual(got, want) {
		t.Errorf("Repos = %v, want %v", got, want)
	}
}
