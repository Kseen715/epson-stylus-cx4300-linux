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

type ldapSettings struct{ URL, BaseDN, BindDN, BindPassword string }

func newLDAPAuth(settings ldapSettings, rules groupRules, secret string,
	ttl, refreshTTL time.Duration) (*auth, error) {
	u, err := url.Parse(settings.URL)
	if err != nil || u.Scheme != "ldaps" || u.Hostname() == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("ldap-url must be ldaps://host[:port]")
	}
	if settings.BindPassword == "" || rules.Users == "" ||
		rules.Admins == "" || rules.Users == rules.Admins {
		return nil, errors.New(
			"LDAP requires bind credentials and distinct access groups",
		)
	}
	for _, dn := range []string{settings.BaseDN, settings.BindDN} {
		if dn == "" {
			return nil, errors.New("LDAP requires base and bind DNs")
		}
		if _, err := ldap.ParseDN(dn); err != nil {
			return nil, err
		}
	}
	a, err := newTokenAuth(secret, ttl, refreshTTL)
	if err != nil {
		return nil, err
	}
	a.ldap, a.groups = &settings, rules
	return a, nil
}

func (a *auth) authenticate(username, password string) (userProfile, error) {
	if username == "" || password == "" {
		return userProfile{}, errors.New("invalid credentials")
	}
	if a.ldap != nil {
		return a.ldapLogin(username, password)
	}
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(a.user))
	passOK := subtle.ConstantTimeCompare([]byte(password), []byte(a.pass))
	if userOK&passOK != 1 {
		return userProfile{}, errors.New("invalid credentials")
	}
	return userProfile{Username: a.user, Name: a.user}, nil
}

func (a *auth) ldapLogin(username, password string) (userProfile, error) {
	conn, err := ldap.DialURL(a.ldap.URL,
		ldap.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}),
		ldap.DialWithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12}))
	if err != nil {
		return userProfile{}, err
	}
	defer conn.Close()
	conn.SetTimeout(5 * time.Second)
	if err := conn.Bind(a.ldap.BindDN, a.ldap.BindPassword); err != nil {
		return userProfile{}, err
	}
	result, err := conn.Search(ldap.NewSearchRequest(
		"ou=users,"+a.ldap.BaseDN,
		ldap.ScopeWholeSubtree,
		ldap.NeverDerefAliases,
		2,
		5,
		false,
		"(&(objectClass=user)(cn="+ldap.EscapeFilter(username)+"))",
		[]string{"cn", "name", "mail", "memberOf"},
		nil,
	))
	if err != nil {
		return userProfile{}, err
	}
	if len(result.Entries) != 1 {
		return userProfile{}, errors.New("user not found")
	}
	entry := result.Entries[0]
	profile := a.ldapProfile(entry)
	if profile.Role == "" {
		return userProfile{}, errors.New("group access denied")
	}
	if err := conn.Bind(entry.DN, password); err != nil {
		return userProfile{}, err
	}
	return profile, nil
}

func (a *auth) ldapProfile(entry *ldap.Entry) userProfile {
	profile := userProfile{Username: entry.GetAttributeValue("cn"),
		Name: entry.GetAttributeValue(
			"name",
		), Email: entry.GetAttributeValue("mail")}
	for _, membership := range entry.GetAttributeValues("memberOf") {
		for _, group := range []string{a.groups.Users, a.groups.Admins} {
			actual, err := ldap.ParseDN(membership)
			expected, parseErr := ldap.ParseDN("cn=" + ldap.EscapeDN(group) +
				",ou=groups," + a.ldap.BaseDN)
			if err == nil && parseErr == nil && actual.EqualFold(expected) {
				profile.Groups = append(profile.Groups, group)
			}
		}
	}
	profile.Role = a.groups.role(profile.Groups)
	return profile
}
