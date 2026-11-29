package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type oidcSettings struct{ Issuer, ClientID, ClientSecret, RedirectURL string }

type oidcLogin struct {
	auth     *auth
	config   oauth2.Config
	verifier *oidc.IDTokenVerifier
	client   *http.Client
}

func httpsURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// Discovery and JWT validation belong to the OIDC library, not this app.
// Keep discovery and transport validation in one startup transaction.
func newOIDCLogin(
	ctx context.Context,
	s oidcSettings,
	a *auth,
) (*oidcLogin, error) {
	if !httpsURL(s.Issuer) || !httpsURL(s.RedirectURL) ||
		s.ClientID == "" || s.ClientSecret == "" || a.users == nil {
		return nil, errors.New(
			"OIDC requires HTTPS, client credentials and users-file",
		)
	}
	redirect, _ := url.Parse(s.RedirectURL)
	if redirect.Path != "/auth/callback" {
		return nil, errors.New("OIDC redirect path must be /auth/callback")
	}
	client, _ := ctx.Value(oauth2.HTTPClient).(*http.Client)
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}}
	}
	ctx = oidc.ClientContext(ctx, client)
	provider, err := oidc.NewProvider(ctx, s.Issuer)
	if err != nil {
		return nil, err
	}
	var metadata struct {
		JWKS string `json:"jwks_uri"`
	}
	if err := provider.Claims(&metadata); err != nil {
		return nil, err
	}
	if !httpsURL(metadata.JWKS) {
		return nil, errors.New("OIDC keys must use HTTPS")
	}
	endpoint := provider.Endpoint()
	if !httpsURL(endpoint.AuthURL) || !httpsURL(endpoint.TokenURL) {
		return nil, errors.New("OIDC provider endpoints must use HTTPS")
	}
	return &oidcLogin{auth: a, client: client,
		config: oauth2.Config{
			ClientID:     s.ClientID,
			ClientSecret: s.ClientSecret,
			RedirectURL:  s.RedirectURL,
			Endpoint:     endpoint,
			Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: s.ClientID})}, nil
}

func (o *oidcLogin) callback(w http.ResponseWriter, r *http.Request) {
	flow, err := o.readFlow(r, time.Now())
	if err != nil || r.URL.Query().Get("code") == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "Invalid or expired sign-in",
		})
		return
	}
	o.flowCookie(w, "", -1)
	profile, err := o.exchange(r, flow)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, errorResponse{
			Error: "SSO authentication failed",
		})
		return
	}
	if err := o.auth.users.login(profile); err != nil {
		writeJSON(w, http.StatusForbidden, errorResponse{
			Error: "Account unavailable",
		})
		return
	}
	session := *o.auth
	session.user = profile.Username
	session.secureCookies = true
	if _, _, err := session.setTokens(w, time.Now()); err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{
			Error: "Cannot create session",
		})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Verify the complete token before deriving a stored identity.
func (o *oidcLogin) exchange(
	r *http.Request,
	flow oidcFlow,
) (userProfile, error) {
	ctx := oidc.ClientContext(r.Context(), o.client)
	token, err := o.config.Exchange(ctx, r.URL.Query().Get("code"),
		oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		return userProfile{}, err
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return userProfile{}, errors.New("missing ID token")
	}
	verified, err := o.verifier.Verify(ctx, raw)
	if err != nil {
		return userProfile{}, err
	}
	if verified.Subject == "" || verified.Nonce != flow.Nonce {
		return userProfile{}, errors.New("invalid ID token nonce or subject")
	}
	var identity struct {
		Username string   `json:"preferred_username"`
		Name     string   `json:"name"`
		Email    string   `json:"email"`
		Groups   []string `json:"groups"`
	}
	if err := verified.Claims(&identity); err != nil {
		return userProfile{}, err
	}
	role := o.auth.groups.role(identity.Groups)
	if identity.Username == "" || role == "" {
		return userProfile{}, errors.New("group access denied")
	}
	groups := []string{}
	for _, group := range []string{o.auth.groups.Users, o.auth.groups.Admins} {
		if slices.Contains(identity.Groups, group) {
			groups = append(groups, group)
		}
	}
	return userProfile{Username: identity.Username, Name: identity.Name,
		Email: identity.Email, Groups: groups, Role: role}, nil
}
