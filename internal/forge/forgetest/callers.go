package forgetest

import (
	"errors"
	"testing"

	"github.com/badilhq/badil/internal/forge"
)

// callerActor is the login the suite's caller credentials name.
const callerActor = "octocat"

// mint mints c with the harness, skipping t when the forge has no caller
// identity (ErrNotSupported).
func mint(t *testing.T, h Harness, c Credential) string {
	t.Helper()
	credential, err := h.MintCredential(t.Context(), c)
	arranged(t, "mint a caller credential", err)
	return credential
}

// callers returns the provider's caller identity, failing t when it has
// none.
func callers(t *testing.T, h Harness) forge.CallerVerifier {
	t.Helper()
	v, ok := h.Provider().Callers()
	if !ok || v == nil {
		t.Fatalf("Callers() = %v, %v; want the caller identity of the credentials the harness mints", v, ok)
	}
	return v
}

// testCallerIdentity checks VerifyCaller: a valid credential is the caller
// of the harness repository and its actor; a credential for another
// audience, expired, with a stale repository ID or not a credential at all
// is forge.ErrCallerInvalid.
func testCallerIdentity(t *testing.T, h Harness) {
	valid := mint(t, h, Credential{Actor: callerActor})
	v := callers(t, h)
	got, err := v.VerifyCaller(t.Context(), valid)
	if err != nil || !sameRepo(got.Repo, h.Repo()) || got.Actor != callerActor {
		t.Errorf("VerifyCaller(valid) = %+v, %v; want repo %q and actor %q", got, err, h.Repo(), callerActor)
	}
	for _, tc := range []struct {
		name       string
		credential func(t *testing.T) string
	}{
		{"wrong audience", func(t *testing.T) string {
			return mint(t, h, Credential{Actor: callerActor, WrongAudience: true})
		}},
		{"expired", func(t *testing.T) string { return mint(t, h, Credential{Actor: callerActor, Expired: true}) }},
		{"stale repository id", func(t *testing.T) string {
			return mint(t, h, Credential{Actor: callerActor, StaleRepoID: true})
		}},
		{"not a token", func(*testing.T) string { return "not-a-token" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, verifyErr := v.VerifyCaller(t.Context(), tc.credential(t))
			if !errors.Is(verifyErr, forge.ErrCallerInvalid) {
				t.Errorf("VerifyCaller = %+v, %v; want forge.ErrCallerInvalid", c, verifyErr)
			}
		})
	}
}

// testCallerIdentityUnavailable checks that a valid credential is
// forge.ErrCallerUnavailable when the issuer cannot be reached before any
// verification.
func testCallerIdentityUnavailable(t *testing.T, h Harness) {
	valid := mint(t, h, Credential{Actor: callerActor})
	v := callers(t, h)
	arranged(t, "stop the issuer", h.StopIssuer(t.Context()))
	got, err := v.VerifyCaller(t.Context(), valid)
	if !errors.Is(err, forge.ErrCallerUnavailable) {
		t.Errorf("VerifyCaller = %+v, %v; want forge.ErrCallerUnavailable", got, err)
	}
}
