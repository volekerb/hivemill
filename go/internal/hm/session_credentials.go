package hm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"factory/go/internal/workercred"
)

// sessionCredentialPolicy preserves the legacy role opt-in and read/write
// selection while mapping the native task roles to their existing policy names.
func (r *Runner) sessionCredentialPolicy(l Launch, home string) (string, error) {
	read := func(key, fallback string) (string, error) {
		var value string
		s, err := r.sq()
		if err != nil {
			return "", fmt.Errorf("worker credential policy unavailable")
		}
		err = s.db.QueryRow(`SELECT value FROM config WHERE key=?`, key).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) {
			return fallback, nil
		}
		return strings.TrimSpace(value), err
	}
	roles, err := read("worker_gh_roles", "")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	role := l.Role
	switch role {
	case "task":
		role = "coder"
	case "task-judge":
		role = "judge"
	}
	has := func(list string) bool {
		for _, v := range strings.Split(list, ",") {
			if v = strings.TrimSpace(v); v == role || v == l.Role {
				return true
			}
		}
		return false
	}
	if !has(roles) {
		return "", nil
	}
	rw, err := read("gh_rw_roles", "coder,judge,cleaner")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	kind := "ro"
	if has(rw) {
		kind = "rw"
	}
	token, err := read("gh_token_"+kind, "")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	if token == "" {
		token = filepath.Join("~", ".config", "factory", "gh-worker-"+kind+"-token")
	}
	if strings.HasPrefix(token, "~/") {
		token = filepath.Join(home, token[2:])
	} else {
		token = r.mapHome(token, home)
	}
	repos, err := read("worker_gh_repos", "")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	if repos == "" {
		url, err := read("factory_remote_url", "")
		if err != nil || !strings.HasPrefix(url, "https://github.com/") {
			return "", fmt.Errorf("worker credential repositories unavailable")
		}
		repos = strings.TrimSuffix(strings.TrimPrefix(url, "https://github.com/"), ".git")
	}
	var slugs []string
	for _, repo := range strings.Split(repos, ",") {
		if repo = strings.TrimSpace(repo); repo != "" {
			slugs = append(slugs, repo)
		}
	}
	b, err := json.Marshal(workercred.Session{Home: home, Agent: l.Name, TokenPath: token, Repos: slugs})
	return string(b), err
}
