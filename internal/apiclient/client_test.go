package apiclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/badilhq/badil/internal/api"
	"github.com/badilhq/badil/internal/apiclient"
)

func TestGet_StaticToken(t *testing.T) {
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	for token, want := range map[string]string{"tok": "Bearer tok", "": ""} {
		if _, _, err := apiclient.New(srv.URL, apiclient.StaticToken(token)).
			Get(context.Background(), apiclient.PreviewsPath); err != nil {
			t.Fatal(err)
		}
		if got := auth.Load(); got != want {
			t.Errorf("token %q: Authorization = %q, want %q", token, got, want)
		}
	}
}

func TestWait_TokenErrorStopsAtOnce(t *testing.T) {
	var requests, tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	cause := errors.New("id token request: 500 Internal Server Error: boom")
	token := func(context.Context) (string, error) {
		tokenCalls.Add(1)
		return "", cause
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := apiclient.New(srv.URL, token).Wait(ctx, apiclient.SlugWaitPath("x"), time.Millisecond,
		func(string) bool { return false }, func(*api.WaitResponse) {})
	te, ok := errors.AsType[*apiclient.TokenError](err)
	if !ok || !errors.Is(te, cause) {
		t.Fatalf("error = %v, want a *TokenError wrapping the cause", err)
	}
	if err.Error() != cause.Error() {
		t.Errorf("error = %q, want %q", err, cause)
	}
	if tokenCalls.Load() != 1 || requests.Load() != 0 {
		t.Errorf("token calls = %d, requests = %d, want 1 and 0", tokenCalls.Load(), requests.Load())
	}
}

func TestWait_5xxStillRetried(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"state":"ready"}`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, _, err := apiclient.New(srv.URL, apiclient.StaticToken("tok")).
		Wait(ctx, apiclient.SlugWaitPath("x"), time.Millisecond,
			func(state string) bool { return state == "ready" }, func(*api.WaitResponse) {})
	if err != nil || resp.State != "ready" || requests.Load() != 2 {
		t.Errorf("resp %v err %v after %d requests, want ready after 2", resp, err, requests.Load())
	}
}
