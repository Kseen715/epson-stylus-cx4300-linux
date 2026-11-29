package main

import (
	"context"
	"errors"
	"time"
)

type directoryOptions struct {
	LDAP      ldapSettings
	OIDC      oidcSettings
	Groups    groupRules
	UsersFile string
}

// Keep startup validation and provider setup together to fail closed.
func newLoginAuth(options directoryOptions, user, password, secret string,
	ttl, refreshTTL time.Duration) (*auth, error) {
	hasLDAP := options.LDAP != (ldapSettings{})
	hasOIDC := options.OIDC != (oidcSettings{})
	if !hasLDAP && !hasOIDC {
		return newAuth(user, password, secret, ttl, refreshTTL)
	}
	if user != "" || password != "" {
		return nil, errors.New(
			"remove auth-user/auth-password for directory login",
		)
	}
	if options.Groups.Users == "" || options.Groups.Admins == "" ||
		options.Groups.Users == options.Groups.Admins {
		return nil, errors.New(
			"directory login requires distinct access groups",
		)
	}
	var a *auth
	var err error
	if hasLDAP {
		a, err = newLDAPAuth(
			options.LDAP,
			options.Groups,
			secret,
			ttl,
			refreshTTL,
		)
	} else {
		a, err = newTokenAuth(secret, ttl, refreshTTL)
	}
	if err != nil {
		return nil, err
	}
	a.groups = options.Groups
	a.users, err = openUsers(options.UsersFile)
	if err != nil {
		return nil, err
	}
	if hasOIDC {
		a.oidc, err = newOIDCLogin(context.Background(), options.OIDC, a)
		if err != nil {
			return nil, err
		}
	}
	return a, nil
}
