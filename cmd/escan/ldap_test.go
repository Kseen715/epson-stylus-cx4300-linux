package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLDAPConfigurationFailsClosed(t *testing.T) {
	for _, url := range []string{
		"ldap://auth.example:389", "https://auth.example", "ldaps://",
		"ldaps://auth.example/path",
	} {
		if _, err := newLDAPAuth("you", url, "dc=example", "",
			time.Minute, time.Hour); err == nil {
			t.Errorf("accepted unsafe LDAP URL %q", url)
		}
	}
	if _, err := newLDAPAuth("", "ldaps://auth.example:636",
		"dc=example", "", time.Minute, time.Hour); err == nil {
		t.Fatal("accepted missing allowed user")
	}
	a, err := newLDAPAuth("you", "ldaps://auth.example:636",
		"dc=example", "", time.Minute, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, credentials := range [][2]string{{"other", "password"}, {"you", ""}} {
		if a.checkPassword(credentials[0], credentials[1]) {
			t.Fatal("accepted disallowed user or empty password")
		}
	}
}

// The integration runner supplies a disposable authentik user.
func TestLDAPDirectoryLogin(t *testing.T) {
	address := os.Getenv("ESCAN_TEST_LDAP_URL")
	if address == "" {
		t.Skip("set ESCAN_TEST_LDAP_URL for directory integration")
	}
	user := os.Getenv("ESCAN_TEST_USER")
	password := os.Getenv("ESCAN_TEST_PASSWORD")
	a, err := newLDAPAuth(user, address, os.Getenv("ESCAN_TEST_BASE_DN"),
		"", time.Minute, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	a.secureCookies = true
	if !a.checkPassword(user, password) {
		t.Fatal("directory rejected valid credentials")
	}
	if a.checkPassword(user, password+"wrong") {
		t.Fatal("accepted wrong password")
	}
	request := httptest.NewRequest(http.MethodPost, "/api/login",
		strings.NewReader(fmt.Sprintf(`{"user":%q,"password":%q}`,
			user, password)))
	response := httptest.NewRecorder()
	a.handleLogin(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("login status %d", response.Code)
	}
	checkDirectoryTokens(t, a, response)
}

func checkDirectoryTokens(t *testing.T, a *auth,
	response *httptest.ResponseRecorder) {
	t.Helper()
	for _, cookie := range response.Result().Cookies() {
		if !cookie.Secure || !cookie.HttpOnly ||
			cookie.SameSite != http.SameSiteStrictMode {
			t.Fatal("unsafe authentication cookie")
		}
	}
	var tokens tokenResponse
	if err := json.Unmarshal(response.Body.Bytes(), &tokens); err != nil {
		t.Fatal(err)
	}
	if err := a.verify(tokens.Token, accessKind, time.Now()); err != nil {
		t.Fatal(err)
	}
	refresh := httptest.NewRequest(http.MethodPost, "/api/refresh", nil)
	refresh.Header.Set("Authorization", "Bearer "+tokens.RefreshToken)
	renewed := httptest.NewRecorder()
	a.handleRefresh(renewed, refresh)
	if renewed.Code != http.StatusOK {
		t.Fatalf("refresh status %d", renewed.Code)
	}
}

func TestLDAPRejectsUntrustedTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	a, err := newLDAPAuth("you", strings.Replace(srv.URL, "https://", "ldaps://", 1),
		"dc=example", "", time.Minute, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if a.checkPassword("you", "secret") {
		t.Fatal("trusted an unknown certificate")
	}
}

func TestLDAPRefreshCannotExtendDirectorySession(t *testing.T) {
	a := testAuth(t)
	a.ldapURL = "ldaps://auth.example"
	now := time.Now().Truncate(time.Second)
	refresh, _ := a.mint(refreshKind, time.Hour, now)
	later := now.Add(59 * time.Minute)
	w := httptest.NewRecorder()
	access, renewed, err := a.renewTokens(w, refresh, later)
	if err != nil {
		t.Fatal(err)
	}
	afterDeadline := now.Add(time.Hour)
	if a.verify(renewed, refreshKind, afterDeadline) == nil ||
		a.verify(access, accessKind, afterDeadline) == nil {
		t.Fatal("refresh extended the original directory login deadline")
	}
}
