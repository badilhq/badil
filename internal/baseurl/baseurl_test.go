package baseurl_test

import (
	"errors"
	"testing"

	"github.com/badilhq/badil/internal/baseurl"
)

func TestParseBaseURL(t *testing.T) {
	u, err := baseurl.ParseBaseURL("https://ghe.example.com:8443/api/v3/")
	if err != nil || u.Host != "ghe.example.com:8443" || u.Path != "/api/v3/" {
		t.Fatalf("ParseBaseURL = %v, %v; want host ghe.example.com:8443 and path /api/v3/", u, err)
	}
}

func TestParseBaseURL_Errors(t *testing.T) {
	cases := []struct {
		raw, want string
	}{
		{"https://ghe.example.com/%zz", `must be a URL: invalid URL escape "%zz"`},
		{"ssh://ghe.example.com", `must be an https or http URL, got scheme "ssh"`},
		{"https://", "must have a host"},
		{"https://user:s3cret@ghe.example.com", "must not contain user info"},
		{"https://ghe.example.com?x=1", "must not have a query"},
		{"https://ghe.example.com?", "must not have a query"},
		{"https://ghe.example.com#f", "must not have a fragment"},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			_, err := baseurl.ParseBaseURL(tc.raw)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := baseurl.ParseBaseURL("https://user@ghe.example.com"); !errors.Is(err, baseurl.ErrUserInfo) {
		t.Errorf("err = %v, want ErrUserInfo", err)
	}
}
