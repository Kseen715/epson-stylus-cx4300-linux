package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestIncompleteDirectoryConfigurationNeverRunsOpen(t *testing.T) {
	options := directoryOptions{Groups: testGroupRules(),
		UsersFile: filepath.Join(t.TempDir(), "users.json")}
	options.LDAP = testLDAPSettings()
	if _, err := newLoginAuth(options, "legacy", "password", "",
		time.Minute, time.Hour); err == nil {
		t.Fatal("directory configuration retained a local credential fallback")
	}
	options.UsersFile = ""
	if _, err := newLoginAuth(options, "", "", "",
		time.Minute, time.Hour); err == nil {
		t.Fatal("directory login started without its user registry")
	}
	options.LDAP = ldapSettings{}
	options.OIDC.Issuer = "https://auth.example/"
	if _, err := newLoginAuth(options, "", "", "",
		time.Minute, time.Hour); err == nil {
		t.Fatal("partial OIDC configuration silently disabled authentication")
	}
}
