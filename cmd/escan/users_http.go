package main

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"os"
	"strings"
	"time"
)

type currentUserKey struct{}

var loginPage = template.Must(template.ParseFS(webFS, "web/login.html"))

func (a *auth) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := loginPage.Execute(w, a.oidc != nil); err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{
			Error: "Cannot render login",
		})
	}
}

func currentUser(r *http.Request) userProfile {
	user, _ := r.Context().Value(currentUserKey{}).(userProfile)
	return user
}

func (a *auth) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentUser(r))
}

func (a *auth) handleUsers(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeJSON(w, http.StatusForbidden, errorResponse{
			Error: "Administrator access required",
		})
		return
	}
	writeJSON(w, http.StatusOK, a.users.list())
}

type userUpdate struct {
	Disabled *bool `json:"disabled"`
}

func (a *auth) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	if actor.Role != "admin" {
		writeJSON(w, http.StatusForbidden, errorResponse{
			Error: "Administrator access required",
		})
		return
	}
	username := strings.TrimPrefix(r.URL.Path, "/api/users/")
	if username == actor.Username {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "Cannot block your own account",
		})
		return
	}
	var req userUpdate
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req.Disabled == nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "Expected a disabled boolean",
		})
		return
	}
	if err := a.users.setDisabled(username, *req.Disabled); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, errorResponse{
			Error: "Cannot update user",
		})
		return
	}
	writeJSON(w, http.StatusOK, statusMessage{Status: "updated"})
}

func (a *auth) requestUser(
	w http.ResponseWriter,
	r *http.Request,
) (context.Context, error) {
	now := time.Now()
	c, err := a.readClaims(tokenFrom(r, sessionCookie), accessKind, now)
	if err != nil {
		access, _, renewErr := a.renewTokens(
			w,
			tokenFrom(r, refreshCookie),
			now,
		)
		if renewErr != nil {
			return nil, renewErr
		}
		c, err = a.readClaims(access, accessKind, now)
	}
	if err != nil {
		return nil, err
	}
	user := userProfile{Username: c.Sub}
	if a.users != nil {
		user, err = a.users.get(c.Sub)
		if err != nil {
			return nil, err
		}
	}
	return context.WithValue(r.Context(), currentUserKey{}, user), nil
}

func (a *auth) handleUsersPage(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeJSON(w, http.StatusForbidden, errorResponse{
			Error: "Administrator access required",
		})
		return
	}
	http.ServeFileFS(w, r, webFS, "web/users.html")
}
