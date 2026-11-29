package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// Mutate one issued transaction to verify every browser-binding check.
func TestOIDCStartBindsStateNonceAndPKCEToBrowser(t *testing.T) {
	a := testAuth(t)
	o := &oidcLogin{auth: a, config: oauth2.Config{
		ClientID: "scanner", RedirectURL: "https://scan.example/auth/callback",
		Scopes:   []string{"openid", "profile"},
		Endpoint: oauth2.Endpoint{AuthURL: "https://auth.example/authorize"},
	}}
	w := httptest.NewRecorder()
	o.start(w, httptest.NewRequest(http.MethodGet, "/auth/oidc", nil))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status %d", w.Code)
	}
	target, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing login transaction cookie")
	}
	cookie := cookies[0]
	if !cookie.Secure || !cookie.HttpOnly ||
		cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("unsafe flow cookie")
	}
	r := httptest.NewRequest(http.MethodGet,
		"/auth/callback?state="+target.Query().Get("state"), nil)
	r.AddCookie(cookie)
	flow, err := o.readFlow(r, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	challenge := target.Query().Get("code_challenge")
	expected := oauth2.S256ChallengeFromVerifier(flow.Verifier)
	if target.Query().Get("nonce") != flow.Nonce || challenge != expected {
		t.Fatal("nonce or PKCE does not match browser transaction")
	}
	r.URL.RawQuery = "state=forged"
	if _, err := o.readFlow(r, time.Now()); err == nil {
		t.Fatal("accepted mismatched state")
	}
	r.URL.RawQuery = "state=" + target.Query().Get("state")
	if _, err := o.readFlow(r, time.Now().Add(11*time.Minute)); err == nil {
		t.Fatal("accepted expired transaction")
	}
	r.Header.Set("Cookie", cookie.Name+"="+cookie.Value+"forged")
	if _, err := o.readFlow(r, time.Now()); err == nil {
		t.Fatal("accepted modified transaction")
	}
}
