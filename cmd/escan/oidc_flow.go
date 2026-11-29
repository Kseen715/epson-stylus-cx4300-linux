package main

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const oidcCookie = "escan_oidc"
const oidcFlowTTL = 10 * time.Minute

type oidcFlow struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Expires  int64  `json:"expires"`
}

func (o *oidcLogin) flowCookie(w http.ResponseWriter, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: value,
		Path: "/auth/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   age})
}

func (o *oidcLogin) start(w http.ResponseWriter, r *http.Request) {
	flow := oidcFlow{State: oauth2.GenerateVerifier(),
		Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(),
		Expires: time.Now().Add(oidcFlowTTL).Unix()}
	raw, err := json.Marshal(flow)
	if err != nil {
		writeJSON(w, 500, errorResponse{
			Error: "Cannot start sign-in",
		})
		return
	}
	body := b64(raw)
	signature := b64(o.auth.sign("oidc:" + body))
	o.flowCookie(w, body+"."+signature, int(oidcFlowTTL.Seconds()))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, o.config.AuthCodeURL(flow.State,
		oidc.Nonce(flow.Nonce), oauth2.S256ChallengeOption(flow.Verifier)),
		http.StatusSeeOther)
}

func (o *oidcLogin) readFlow(r *http.Request, now time.Time) (oidcFlow, error) {
	var flow oidcFlow
	cookie, err := r.Cookie(oidcCookie)
	if err != nil {
		return flow, errors.New("missing sign-in transaction")
	}
	body, signature, ok := strings.Cut(cookie.Value, ".")
	got, err := base64.RawURLEncoding.DecodeString(signature)
	if !ok || err != nil || !hmac.Equal(got, o.auth.sign("oidc:"+body)) {
		return flow, errors.New("invalid sign-in transaction")
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return flow, err
	}
	if err := json.Unmarshal(raw, &flow); err != nil {
		return flow, err
	}
	if flow.Expires <= now.Unix() || flow.State == "" ||
		flow.Nonce == "" || flow.Verifier == "" ||
		!hmac.Equal([]byte(flow.State), []byte(r.URL.Query().Get("state"))) {
		return flow, errors.New("expired or mismatched sign-in transaction")
	}
	return flow, nil
}
