package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProfilesPersistAndBlocksRejectExistingTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	users, err := openUsers(path)
	if err != nil {
		t.Fatal(err)
	}
	a := testAuth(t)
	a.users = users
	profile := userProfile{
		Username: "alice",
		Role:     "user",
		Groups:   []string{"scanner-users"},
	}
	if err := users.login(profile); err != nil {
		t.Fatal(err)
	}
	session := *a
	session.user = profile.Username
	token, err := session.mint(accessKind, time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.verify(token, accessKind, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := users.setDisabled("alice", true); err != nil {
		t.Fatal(err)
	}
	if a.verify(token, accessKind, time.Now()) == nil {
		t.Fatal("disabled user retained access")
	}
	reopened, err := openUsers(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.login(profile); err == nil {
		t.Fatal("login cleared persisted block")
	}
}

func TestScannerGroupRules(t *testing.T) {
	rules := groupRules{Users: "scanner-users", Admins: "scanner-admin"}
	for _, test := range []struct {
		groups []string
		role   string
	}{
		{[]string{"scanner-users"}, "user"},
		{[]string{"scanner-admin"}, "admin"},
		{[]string{"unrelated"}, ""},
		{nil, ""},
	} {
		if got := rules.role(test.groups); got != test.role {
			t.Fatalf("role %q", got)
		}
	}
}

func TestUserManagementRequiresAdminAndCannotBlockSelf(t *testing.T) {
	users, err := openUsers(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	a := testAuth(t)
	a.users = users
	for _, role := range []string{"user", "admin"} {
		if err := users.login(userProfile{
			Username: role, Role: role,
		}); err != nil {
			t.Fatal(err)
		}
		session := *a
		session.user = role
		token, _ := session.mint(accessKind, time.Minute, time.Now())
		request := httptest.NewRequest(http.MethodPost, "/api/users/admin",
			strings.NewReader(`{"disabled":true}`))
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		a.guard(http.HandlerFunc(a.handleUserUpdate)).
			ServeHTTP(response, request)
		want := http.StatusForbidden
		if role == "admin" {
			want = http.StatusBadRequest
		}
		if response.Code != want {
			t.Fatalf("%s got %d", role, response.Code)
		}
	}
}

func TestUserManagementRejectsCrossOriginRequests(t *testing.T) {
	a := testAuth(t)
	token, _ := a.mint(accessKind, time.Minute, time.Now())
	request := httptest.NewRequest(http.MethodPost, "/api/users/alice",
		strings.NewReader(`{"disabled":true}`))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	response := httptest.NewRecorder()
	a.guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatal("cross-origin action allowed")
	}
}

func TestProfilesRefuseCorruptionAndKeepStateOnFailedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := openUsers(path); err == nil {
		t.Fatal("silently reset corrupt profiles")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	users, err := openUsers(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.login(userProfile{
		Username: "alice", Role: "user",
	}); err != nil {
		t.Fatal(err)
	}
	users.path = filepath.Join(t.TempDir(), "missing", "users.json")
	if err := users.setDisabled("alice", true); err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	if _, err := users.get("alice"); err != nil {
		t.Fatal("failed write changed memory")
	}
}

func TestRefreshRetainsDirectoryUserAndLoginUpdatesRole(t *testing.T) {
	a := testAuth(t)
	var err error
	a.users, err = openUsers(filepath.Join(t.TempDir(), "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.users.login(userProfile{
		Username: "alice", Role: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	session := *a
	session.user = "alice"
	refresh, _ := session.mint(refreshKind, time.Hour, time.Now())
	response := httptest.NewRecorder()
	access, _, err := a.renewTokens(response, refresh, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.readClaims(access, accessKind, time.Now())
	if err != nil || c.Sub != "alice" {
		t.Fatal("refresh lost user identity")
	}
	if err := a.users.login(userProfile{
		Username: "alice", Role: "user",
	}); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	request.Header.Set("Authorization", "Bearer "+access)
	response = httptest.NewRecorder()
	a.guard(http.HandlerFunc(a.handleUsers)).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatal("old session retained admin role")
	}
}

func TestProfilesCannotBeDownloadedAsScans(t *testing.T) {
	dir := t.TempDir()
	output := &localStore{dir: dir}
	if validateProfileLocation(
		output,
		filepath.Join(dir, "users.json"),
	) == nil {
		t.Fatal("allowed private profiles in downloadable scan directory")
	}
	hidden := filepath.Join(dir, ".users.json")
	if err := validateProfileLocation(output, hidden); err != nil {
		t.Fatal(err)
	}
}
