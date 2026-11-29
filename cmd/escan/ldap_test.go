package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-ldap/ldap/v3"
)

func testLDAPSettings() ldapSettings {
	return ldapSettings{URL: "ldaps://auth.example:636", BaseDN: "dc=example",
		BindDN: "cn=scanner-bind,ou=users,dc=example", BindPassword: "fixture"}
}

func testGroupRules() groupRules {
	return groupRules{Users: "scanner-users", Admins: "scanner-admin"}
}

func TestLDAPConfigurationFailsClosed(t *testing.T) {
	settings := testLDAPSettings()
	for _, address := range []string{"ldap://auth.example:389",
		"https://auth.example", "ldaps://", "ldaps://auth.example/path"} {
		settings.URL = address
		if _, err := newLDAPAuth(settings, testGroupRules(), "",
			time.Minute, time.Hour); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	settings = testLDAPSettings()
	settings.BindPassword = ""
	if _, err := newLDAPAuth(settings, testGroupRules(), "",
		time.Minute, time.Hour); err == nil {
		t.Fatal("accepted missing bind secret")
	}
}

func TestLDAPMembershipUsesFullGroupDN(t *testing.T) {
	a, err := newLDAPAuth(testLDAPSettings(), testGroupRules(), "",
		time.Minute, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ dn, role string }{
		{"cn=scanner-users,ou=groups,dc=example", "user"},
		{"CN=scanner-admin,OU=groups,DC=example", "admin"},
		{"cn=scanner-admin,ou=groups,dc=other", ""},
		{"malformed", ""},
	} {
		entry := ldap.NewEntry("cn=alice,ou=users,dc=example",
			map[string][]string{"cn": {"alice"}, "memberOf": {test.dn}})
		if got := a.ldapProfile(entry).Role; got != test.role {
			t.Fatalf("%s produced role %q", test.dn, got)
		}
	}
}

// One directory fixture covers rejection and session issuance together.
func TestLDAPDirectoryLogin(t *testing.T) {
	address := os.Getenv("ESCAN_TEST_LDAP_URL")
	if address == "" {
		t.Skip("set ESCAN_TEST_LDAP_URL for directory integration")
	}
	settings := ldapSettings{
		URL:          address,
		BaseDN:       os.Getenv("ESCAN_TEST_BASE_DN"),
		BindDN:       os.Getenv("ESCAN_TEST_BIND_DN"),
		BindPassword: os.Getenv("ESCAN_TEST_BIND_PASSWORD"),
	}
	rules := groupRules{Users: os.Getenv("ESCAN_TEST_GROUP"),
		Admins: os.Getenv("ESCAN_TEST_ADMIN_GROUP")}
	a, err := newLDAPAuth(settings, rules, "", time.Minute, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	a.users, err = openUsers(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	user := os.Getenv("ESCAN_TEST_USER")
	password := os.Getenv("ESCAN_TEST_PASSWORD")
	for _, credentials := range [][2]string{
		{user, password + "wrong"}, {user, ""}, {"*)(cn=*)", password},
		{os.Getenv("ESCAN_TEST_OUTSIDER"), password},
	} {
		_, err := a.authenticate(credentials[0], credentials[1])
		if err == nil {
			t.Fatal("accepted invalid credentials or nonmember")
		}
	}
	a.secureCookies = true
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/login",
		strings.NewReader(
			fmt.Sprintf(`{"user":%q,"password":%q}`, user, password),
		),
	)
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
			t.Fatal("unsafe cookie")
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
	settings := testLDAPSettings()
	settings.URL = strings.Replace(srv.URL, "https://", "ldaps://", 1)
	a, err := newLDAPAuth(
		settings,
		testGroupRules(),
		"",
		time.Minute,
		time.Hour,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.authenticate("you", "secret"); err == nil {
		t.Fatal("trusted an unknown certificate")
	}
}

func TestLDAPRefreshCannotExtendDirectorySession(t *testing.T) {
	a := testAuth(t)
	a.ldap = &ldapSettings{URL: "ldaps://auth.example"}
	now := time.Now().Truncate(time.Second)
	refresh, _ := a.mint(refreshKind, time.Hour, now)
	w := httptest.NewRecorder()
	access, renewed, err := a.renewTokens(w, refresh, now.Add(59*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	afterDeadline := now.Add(time.Hour)
	if a.verify(renewed, refreshKind, afterDeadline) == nil ||
		a.verify(access, accessKind, afterDeadline) == nil {
		t.Fatal("refresh extended the original directory login deadline")
	}
}
