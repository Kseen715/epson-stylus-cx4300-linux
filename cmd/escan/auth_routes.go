package main

import "net/http"

func (a *auth) userRoutes() []route {
	return []route{{
		Method: http.MethodGet, Pattern: "/api/me", Handler: a.handleMe,
		Summary: "Current scanner user", Resp: userProfile{},
	}, {
		Method: http.MethodGet, Pattern: "/api/users", Handler: a.handleUsers,
		Summary: "List saved scanner profiles (administrators only)",
		Resp:    []userProfile{},
		Other:   []status{{http.StatusForbidden, "administrator required"}},
	}, {
		Method: http.MethodPost, Pattern: "/api/users/",
		Handler: a.handleUserUpdate,
		Summary: "Block or unblock a saved scanner user (administrators only)",
		Param:   &param{"username", "directory username"},
		Req:     userUpdate{}, Resp: statusMessage{},
		Other: []status{{http.StatusForbidden, "administrator required"},
			{http.StatusBadRequest, "invalid update or own account"},
			{http.StatusNotFound, "unknown user"}},
	}}
}

func (a *auth) oidcRoutes() []route {
	return []route{{
		Method: http.MethodGet, Pattern: "/auth/oidc", Handler: a.oidc.start,
		Summary: "Start OIDC authorization with PKCE",
		Code:    http.StatusSeeOther,
		Type:    "text/html",
	}, {
		Method: http.MethodGet, Pattern: "/auth/callback",
		Handler: a.oidc.callback,
		Summary: "Verify OIDC callback and create a scanner session",
		Code:    http.StatusSeeOther, Type: "text/html",
		Other: []status{{http.StatusBadRequest, "invalid sign-in transaction"},
			{
				http.StatusUnauthorized,
				"invalid identity or missing access group",
			},
			{http.StatusForbidden, "blocked local account"}},
	}}
}
