package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeTokenEndpoint is a GitHub Actions ID token endpoint answering each
// request with the next reply, the last one again once they run out; a nil
// replies answers {"value":"jwt-<n>"} to the n-th request. It records the
// requests' query strings and Authorization headers.
type fakeTokenEndpoint struct {
	mu      sync.Mutex
	replies []reply
	queries []string
	auths   []string
}

func (f *fakeTokenEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.queries = append(f.queries, r.URL.RawQuery)
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	next := reply{http.StatusOK, `{"value":"jwt-` + strconv.Itoa(len(f.queries)) + `"}`}
	if len(f.replies) > 0 {
		next = f.replies[0]
		if len(f.replies) > 1 {
			f.replies = f.replies[1:]
		}
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(next.status)
	_, _ = w.Write([]byte(next.body))
}

// count returns the number of token requests so far.
func (f *fakeTokenEndpoint) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries)
}

// startTokenEndpoint serves replies as the Actions ID token endpoint and sets
// the Actions runtime variables to it, with the request token req-tok, for
// the length of t.
func startTokenEndpoint(t *testing.T, replies ...reply) *fakeTokenEndpoint {
	t.Helper()
	f := &fakeTokenEndpoint{replies: replies}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv(envIDTokenRequestURL, srv.URL+"/idtoken?api-version=2.0")
	t.Setenv(envIDTokenRequestToken, "req-tok")
	return f
}

// runBadilErr runs badil with args and returns its error.
func runBadilErr(t *testing.T, args ...string) error {
	t.Helper()
	root := rootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(args)
	return root.Execute()
}

func TestActionsToken_WaitRequestsATokenPerRequest(t *testing.T) {
	clearClientEnv(t)
	fastRetries(t)
	tokens := startTokenEndpoint(t)
	f, url := startBadil(t,
		reply{http.StatusOK, waitBody("progressing", "")},
		reply{http.StatusServiceUnavailable, `{"error":"ls-remote"}`},
		reply{http.StatusOK, waitBody("ready", "")},
	)
	t.Setenv("BADIL_SERVER", url+"/")
	if _, code := runBadil(t, "wait", "--slug", "feature-x"); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if got := f.auths; len(got) != 3 || got[0] != "Bearer jwt-1" || got[1] != "Bearer jwt-2" ||
		got[2] != "Bearer jwt-3" {
		t.Errorf("badil Authorization = %v, want a new token per request", got)
	}
	if tokens.count() != 3 {
		t.Errorf("token requests = %d, want 3", tokens.count())
	}
	wantQuery := "api-version=2.0&audience=" + strings.ReplaceAll(strings.ReplaceAll(url, ":", "%3A"), "/", "%2F")
	for i := range tokens.count() {
		if tokens.queries[i] != wantQuery {
			t.Errorf("token query %d = %q, want %q", i, tokens.queries[i], wantQuery)
		}
		if tokens.auths[i] != "bearer req-tok" {
			t.Errorf("token Authorization %d = %q, want bearer req-tok", i, tokens.auths[i])
		}
	}
}

func TestActionsToken_ListWithAudience(t *testing.T) {
	clearClientEnv(t)
	tokens := startTokenEndpoint(t)
	f, url := startBadil(t, reply{http.StatusOK, listBody})
	t.Setenv("BADIL_AUDIENCE", "https://env.example.com")
	if _, code := runBadil(t, "list", "--server", url, "--audience", "https://badil.example.com"); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if tokens.count() != 1 || tokens.queries[0] != "api-version=2.0&audience=https%3A%2F%2Fbadil.example.com" {
		t.Errorf("token queries = %v", tokens.queries)
	}
	if len(f.auths) != 1 || f.auths[0] != "Bearer jwt-1" {
		t.Errorf("badil Authorization = %v", f.auths)
	}

	if _, code := runBadil(t, "list", "--server", url); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if tokens.queries[1] != "api-version=2.0&audience=https%3A%2F%2Fenv.example.com" {
		t.Errorf("token query = %q, want BADIL_AUDIENCE's", tokens.queries[1])
	}
}

func TestActionsToken_ExplicitTokenWins(t *testing.T) {
	clearClientEnv(t)
	tokens := startTokenEndpoint(t)
	f, url := startBadil(t, reply{http.StatusOK, waitBody("ready", "")})
	if _, code := runBadil(t, "wait", "--server", url, "--token", "tok", "--slug", "x"); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	t.Setenv("BADIL_TOKEN", "env-tok")
	if _, code := runBadil(t, "list", "--server", url, "--json"); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if tokens.count() != 0 {
		t.Errorf("token requests = %d, want 0", tokens.count())
	}
	if len(f.auths) != 2 || f.auths[0] != "Bearer tok" || f.auths[1] != "Bearer env-tok" {
		t.Errorf("badil Authorization = %v", f.auths)
	}
}

func TestActionsToken_NoToken(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"no actions env":     {},
		"no request token":   {envIDTokenRequestURL: "http://127.0.0.1:1/idtoken"},
		"no request url":     {envIDTokenRequestToken: "req-tok"},
		"audience no source": {"BADIL_AUDIENCE": "https://badil.example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			clearClientEnv(t)
			for k, v := range env {
				t.Setenv(k, v)
			}
			f, url := startBadil(t, reply{http.StatusOK, waitBody("ready", "")})
			for _, args := range [][]string{
				{"wait", "--server", url, "--slug", "x"},
				{"list", "--server", url},
			} {
				err := runBadilErr(t, args...)
				if code := exitCode(err); code != 3 || err.Error() != errNoToken.Error() {
					t.Errorf("%s: exit %d error %v, want 3 and %q", args[0], code, err, errNoToken)
				}
			}
			if got := f.requests(); len(got) != 0 {
				t.Errorf("badil requests = %v, want none", got)
			}
		})
	}
}

func TestActionsToken_RequestFailureExits3AtOnce(t *testing.T) {
	cases := map[string]reply{
		"500":         {http.StatusInternalServerError, "boom"},
		"403":         {http.StatusForbidden, `{"message":"no id-token permission"}`},
		"empty value": {http.StatusOK, `{"value":""}`},
		"no value":    {http.StatusOK, `{}`},
		"not json":    {http.StatusOK, `<html>`},
	}
	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			clearClientEnv(t)
			fastRetries(t)
			tokens := startTokenEndpoint(t, r)
			f, url := startBadil(t, reply{http.StatusOK, waitBody("ready", "")})
			for _, args := range [][]string{
				{"wait", "--server", url, "--slug", "x", "--timeout", "5s"},
				{"list", "--server", url},
			} {
				err := runBadilErr(t, args...)
				if code := exitCode(err); code != 3 || !strings.HasPrefix(err.Error(), "id token request: ") {
					t.Errorf("%s: exit %d error %v, want 3 and an id token request error", args[0], code, err)
				}
			}
			if tokens.count() != 2 {
				t.Errorf("token requests = %d, want one per command", tokens.count())
			}
			if got := f.requests(); len(got) != 0 {
				t.Errorf("badil requests = %v, want none", got)
			}
		})
	}
}

func TestActionsToken_TransportErrorExits3AtOnce(t *testing.T) {
	clearClientEnv(t)
	fastRetries(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	t.Setenv(envIDTokenRequestURL, srv.URL+"/idtoken")
	t.Setenv(envIDTokenRequestToken, "req-tok")
	f, url := startBadil(t, reply{http.StatusOK, waitBody("ready", "")})
	for _, args := range [][]string{
		{"wait", "--server", url, "--slug", "x", "--timeout", "5s"},
		{"list", "--server", url},
	} {
		err := runBadilErr(t, args...)
		if code := exitCode(err); code != 3 || !strings.HasPrefix(err.Error(), "id token request: ") {
			t.Errorf("%s: exit %d error %v, want 3 and an id token request error", args[0], code, err)
		}
	}
	if got := f.requests(); len(got) != 0 {
		t.Errorf("badil requests = %v, want none", got)
	}
}

func TestRequestIDToken_Errors(t *testing.T) {
	long := strings.Repeat("x", 300)
	cases := []struct {
		reply reply
		want  string
	}{
		{reply{http.StatusInternalServerError, long}, "id token request: 500 Internal Server Error: " + long[:200]},
		{reply{http.StatusOK, `{"value":""}`}, "id token request: response has no value"},
		{reply{http.StatusOK, `{"other":"x"}`}, "id token request: response has no value"},
	}
	for _, tc := range cases {
		f := &fakeTokenEndpoint{replies: []reply{tc.reply}}
		srv := httptest.NewServer(f)
		_, err := actionsIDToken(srv.URL+"/idtoken?a=b", "req-tok", "aud")(context.Background())
		srv.Close()
		if err == nil || err.Error() != tc.want {
			t.Errorf("error = %v, want %q", err, tc.want)
		}
		if strings.Contains(err.Error(), "req-tok") {
			t.Errorf("error %q holds the request token", err)
		}
	}
}
