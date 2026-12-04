package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/badilhq/badil/internal/apiclient"
)

// The GitHub Actions runtime variables a job with permissions id-token: write
// gets to request its ID token.
const (
	envIDTokenRequestURL   = "ACTIONS_ID_TOKEN_REQUEST_URL"
	envIDTokenRequestToken = "ACTIONS_ID_TOKEN_REQUEST_TOKEN"
)

// idTokenTimeout bounds one ID token request.
const idTokenTimeout = 10 * time.Second

// idTokenMaxBody caps the body read from the ID token endpoint.
const idTokenMaxBody = 1 << 20

// idTokenErrorHead is how many bytes of a non-2xx body an error quotes.
const idTokenErrorHead = 200

// errNoToken is the error of a command with no token source.
var errNoToken = errors.New(
	"no token: set --token or BADIL_TOKEN, or run in GitHub Actions with permissions id-token: write")

// actionsIDToken returns a TokenFunc that requests a new GitHub Actions ID
// token for audience on each call: GET requestURL with the query parameter
// audience added, authorized by requestToken.
func actionsIDToken(requestURL, requestToken, audience string) apiclient.TokenFunc {
	client := &http.Client{Timeout: idTokenTimeout}
	return func(ctx context.Context) (string, error) {
		token, err := requestIDToken(ctx, client, requestURL, requestToken, audience)
		if err != nil {
			return "", fmt.Errorf("id token request: %w", err)
		}
		return token, nil
	}
}

// requestIDToken requests one ID token for audience and returns the value
// field of the JSON answer.
func requestIDToken(
	ctx context.Context,
	client *http.Client,
	requestURL, requestToken, audience string,
) (string, error) {
	u, err := url.Parse(requestURL)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", envIDTokenRequestURL, err)
	}
	q := u.Query()
	q.Set("audience", audience)
	u.RawQuery = q.Encode()
	//nolint:gosec // the Actions runtime's own endpoint, from its environment
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "bearer "+requestToken)
	resp, err := client.Do(req) //nolint:gosec // the Actions runtime's endpoint
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, idTokenMaxBody))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		head := body[:min(len(body), idTokenErrorHead)]
		return "", fmt.Errorf("%d %s: %s", resp.StatusCode, http.StatusText(resp.StatusCode),
			strings.TrimSpace(string(head)))
	}
	var answer struct {
		Value string `json:"value"`
	}
	if err = json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("parse response: %w", err)
	}
	if answer.Value == "" {
		return "", errors.New("response has no value")
	}
	return answer.Value, nil
}
