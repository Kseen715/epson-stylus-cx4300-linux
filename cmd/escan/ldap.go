package main

import (
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"time"

	"github.com/go-ldap/ldap/v3"
)

// Direct binding needs no directory search account or stored user password.
func newLDAPAuth(user, address, baseDN, secret string,
	ttl, refreshTTL time.Duration) (*auth, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "ldaps" || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("ldap-url must be ldaps://host[:port]")
	}
	if user == "" || baseDN == "" {
		return nil, errors.New("LDAP requires auth-user and ldap-base-dn")
	}
	if _, err := ldap.ParseDN(baseDN); err != nil {
		return nil, errors.New("invalid ldap-base-dn")
	}
	a, err := newAuth(user, "unused", secret, ttl, refreshTTL)
	if err != nil {
		return nil, err
	}
	a.pass = ""
	a.ldapURL, a.ldapBaseDN = address, baseDN
	return a, nil
}

func (a *auth) checkPassword(user, password string) bool {
	if subtle.ConstantTimeCompare([]byte(user), []byte(a.user)) != 1 ||
		password == "" {
		return false
	}
	if a.ldapURL == "" {
		return subtle.ConstantTimeCompare([]byte(password), []byte(a.pass)) == 1
	}
	conn, err := ldap.DialURL(a.ldapURL,
		ldap.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}),
		ldap.DialWithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12}))
	if err != nil {
		return false
	}
	defer conn.Close()
	conn.SetTimeout(5 * time.Second)
	dn := "cn=" + ldap.EscapeDN(user) + ",ou=users," + a.ldapBaseDN
	return conn.Bind(dn, password) == nil
}
