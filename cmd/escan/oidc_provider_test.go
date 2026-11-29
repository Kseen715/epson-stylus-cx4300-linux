package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

type oidcFixture struct {
	key      *rsa.PrivateKey
	public   rsa.PublicKey
	server   *httptest.Server
	claims   map[string]any
	verifier string
}

func newOIDCFixture(t *testing.T) (*oidcFixture, *oidcLogin) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &oidcFixture{key: key, public: key.PublicKey}
	fixture.server = httptest.NewTLSServer(http.HandlerFunc(fixture.serve))
	t.Cleanup(fixture.server.Close)
	a := testAuth(t)
	a.groups = testGroupRules()
	a.users, err = openUsers(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	settings := oidcSettings{Issuer: fixture.server.URL, ClientID: "scanner",
		ClientSecret: "fixture-secret",
		RedirectURL:  "https://scan.example/auth/callback"}
	ctx := oidc.ClientContext(context.Background(), fixture.server.Client())
	login, err := newOIDCLogin(ctx, settings, a)
	if err != nil {
		t.Fatal(err)
	}
	a.oidc = login
	return fixture, login
}

// One server owns discovery, keys and token exchange for this flow.
func (f *oidcFixture) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		issuer := f.server.URL
		json.NewEncoder(w).Encode(map[string]any{"issuer": f.server.URL,
			"authorization_endpoint":                issuer + "/authorize",
			"token_endpoint":                        f.server.URL + "/token",
			"jwks_uri":                              f.server.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"}})
	case "/keys":
		json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{
			"kty": "RSA", "kid": "fixture", "alg": "RS256", "use": "sig",
			"n": b64(f.public.N.Bytes()), "e": "AQAB"}}})
	case "/token":
		r.ParseForm()
		client, secret, ok := r.BasicAuth()
		if !ok || client != "scanner" || secret != "fixture-secret" ||
			r.Form.Get(
				"code_verifier",
			) != f.verifier || r.Form.Get("code") != "fixture" {
			http.Error(w, "invalid code exchange", http.StatusBadRequest)
			return
		}
		body, _ := json.Marshal(f.claims)
		input := b64(
			[]byte(`{"alg":"RS256","kid":"fixture"}`),
		) + "." + b64(
			body,
		)
		digest := sha256.Sum256([]byte(input))
		signature, err := rsa.SignPKCS1v15(
			rand.Reader,
			f.key,
			crypto.SHA256,
			digest[:],
		)
		if err != nil {
			http.Error(w, "signing failed", 500)
			return
		}
		json.NewEncoder(w).
			Encode(map[string]any{"access_token": "fixture-access",
				"token_type": "Bearer",
				"id_token":   input + "." + b64(signature)})
	default:
		http.NotFound(w, r)
	}
}

func (f *oidcFixture) callbackRequest(
	t *testing.T,
	o *oidcLogin,
) *http.Request {
	t.Helper()
	started := httptest.NewRecorder()
	o.start(started, httptest.NewRequest(http.MethodGet, "/auth/oidc", nil))
	target, err := url.Parse(started.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(
		http.MethodGet,
		"/auth/callback?code=fixture&state="+
			target.Query().Get("state"),
		nil,
	)
	request.AddCookie(started.Result().Cookies()[0])
	flow, err := o.readFlow(request, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.verifier = flow.Verifier
	f.claims = map[string]any{"iss": f.server.URL, "sub": "directory-subject",
		"aud": "scanner", "iat": time.Now().Unix(),
		"exp":   time.Now().Add(time.Hour).Unix(),
		"nonce": flow.Nonce, "preferred_username": "alice", "name": "Alice",
		"email": "alice@example.com", "groups": []string{"scanner-users"}}
	return request
}

// Each claim mutation uses the same real signature and exchange path.
func TestOIDCCallbackValidatesIdentityAndGroups(t *testing.T) {
	for _, test := range []struct {
		name, claim string
		value       any
		want        int
	}{
		{name: "member", want: http.StatusSeeOther},
		{name: "nonmember", claim: "groups",
			value: []string{"other"}, want: 401},
		{name: "wrong nonce", claim: "nonce", value: "wrong", want: 401},
		{name: "wrong audience", claim: "aud", value: "other", want: 401},
		{name: "wrong issuer", claim: "iss",
			value: "https://other.example", want: 401},
		{name: "expired", claim: "exp",
			value: time.Now().Add(-time.Hour).Unix(), want: 401},
		{name: "missing username", claim: "preferred_username",
			value: "", want: 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture, login := newOIDCFixture(t)
			request := fixture.callbackRequest(t, login)
			if test.claim != "" {
				fixture.claims[test.claim] = test.value
			}
			response := httptest.NewRecorder()
			login.callback(response, request)
			if response.Code != test.want {
				t.Fatalf("status %d", response.Code)
			}
			profiles := login.auth.users.list()
			if test.want == http.StatusSeeOther {
				if len(profiles) != 1 || profiles[0].Username != "alice" ||
					profiles[0].Role != "user" {
					t.Fatal("missing saved user profile")
				}
			} else if len(profiles) != 0 {
				t.Fatal("saved an unauthenticated identity")
			}
		})
	}
}

func TestOIDCBlockedUserAndForgedSignatureAreRejected(t *testing.T) {
	fixture, login := newOIDCFixture(t)
	request := fixture.callbackRequest(t, login)
	if err := login.auth.users.login(userProfile{
		Username: "alice", Role: "user",
	}); err != nil {
		t.Fatal(err)
	}
	if err := login.auth.users.setDisabled("alice", true); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	login.callback(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatal("blocked user logged in")
	}
	// Replace the signing key without changing the trusted public key or ID.
	if err := login.auth.users.setDisabled("alice", false); err != nil {
		t.Fatal(err)
	}
	var err error
	fixture.key, err = rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	request = fixture.callbackRequest(t, login)
	response = httptest.NewRecorder()
	login.callback(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatal("forged signature accepted")
	}
}
