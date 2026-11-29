package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type groupRules struct{ Users, Admins string }

func (g groupRules) role(groups []string) string {
	if g.Admins != "" && slices.Contains(groups, g.Admins) {
		return "admin"
	}
	if g.Users != "" && slices.Contains(groups, g.Users) {
		return "user"
	}
	return ""
}

type userProfile struct {
	Username  string    `json:"username"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Groups    []string  `json:"groups"`
	Role      string    `json:"role"`
	Disabled  bool      `json:"disabled"`
	LastLogin time.Time `json:"lastLogin"`
}

type userStore struct {
	mu       sync.Mutex
	path     string
	profiles map[string]userProfile
}

func openUsers(path string) (*userStore, error) {
	if path == "" {
		return nil, errors.New("users-file is required")
	}
	store := &userStore{path: path, profiles: map[string]userProfile{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		directory, statErr := os.Stat(filepath.Dir(path))
		if statErr != nil {
			return nil, statErr
		}
		if !directory.IsDir() {
			return nil, errors.New("invalid users directory")
		}
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("users-file must be private (mode 0600)")
	}
	if err := json.Unmarshal(raw, &store.profiles); err != nil {
		return nil, err
	}
	if store.profiles == nil {
		return nil, errors.New("invalid users-file")
	}
	for key, p := range store.profiles {
		if key == "" || key != p.Username ||
			(p.Role != "user" && p.Role != "admin") {
			return nil, errors.New("invalid saved user profile")
		}
	}
	return store, nil
}

func (s *userStore) get(username string) (userProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[username]
	if !ok || p.Disabled {
		return p, errors.New("user is not allowed")
	}
	p.Groups = slices.Clone(p.Groups)
	return p, nil
}

func (s *userStore) list() []userProfile {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]userProfile, 0, len(s.profiles))
	for _, p := range s.profiles {
		p.Groups = slices.Clone(p.Groups)
		result = append(result, p)
	}
	slices.SortFunc(result, func(a, b userProfile) int {
		return strings.Compare(a.Username, b.Username)
	})
	return result
}

func (s *userStore) login(p userProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Username == "" || (p.Role != "user" && p.Role != "admin") {
		return errors.New("user is not allowed")
	}
	if s.profiles[p.Username].Disabled {
		return errors.New("user is blocked")
	}
	p.LastLogin = time.Now().UTC()
	p.Groups = slices.Clone(p.Groups)
	return s.save(p)
}

func (s *userStore) setDisabled(username string, disabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.profiles[username]
	if !ok {
		return os.ErrNotExist
	}
	p.Disabled = disabled
	return s.save(p)
}

// Persist before publishing the change; failed writes keep the old state.
func (s *userStore) save(p userProfile) error {
	profiles := make(map[string]userProfile, len(s.profiles)+1)
	for key, value := range s.profiles {
		profiles[key] = value
	}
	profiles[p.Username] = p
	file, err := os.CreateTemp(filepath.Dir(s.path), ".escan-users-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := json.NewEncoder(file).Encode(profiles); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), s.path); err != nil {
		return err
	}
	s.profiles = profiles
	return nil
}

// Local downloads must never expose the private user registry.
func validateProfileLocation(dest store, path string) error {
	local, ok := dest.(*localStore)
	if !ok {
		return nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return err
	}
	output, err := filepath.EvalSymlinks(local.dir)
	if err != nil {
		return err
	}
	if parent == output && validName(filepath.Base(absolute)) {
		return errors.New(
			"users-file must be outside the scan directory or dot-prefixed",
		)
	}
	return nil
}
