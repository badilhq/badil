// Package baseurl validates the http(s) base URLs of badil's settings.
package baseurl

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrUserInfo is ParseBaseURL's error for a URL with user info.
var ErrUserInfo = errors.New("must not contain user info")

// ParseBaseURL parses raw as an https or http URL with a host, no user info
// (ErrUserInfo), query or fragment. The URL stays out of its error: it may
// hold credentials. Its error reads after the setting's name.
func ParseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if ue, ok := errors.AsType[*url.Error](err); ok {
		err = ue.Err
	}
	switch {
	case err != nil:
		return nil, fmt.Errorf("must be a URL: %w", err)
	case u.Scheme != "https" && u.Scheme != "http":
		return nil, fmt.Errorf("must be an https or http URL, got scheme %q", u.Scheme)
	case u.Hostname() == "":
		return nil, errors.New("must have a host")
	case u.User != nil:
		return nil, ErrUserInfo
	case u.RawQuery != "" || u.ForceQuery:
		return nil, errors.New("must not have a query")
	case strings.Contains(raw, "#"):
		return nil, errors.New("must not have a fragment")
	}
	return u, nil
}
