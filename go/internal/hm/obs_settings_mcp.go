package hm

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Settings, Connectors / MCP (/settings/mcp): the MCP servers each role's sessions get, read from the role settings
// templates (roles/hivemill/<role>.json.in) and every registered project's .mcp.json. Read-only: adding a server
// changes what a session can reach past the guard, so it stays a reviewed change.
//
// Redaction: a server's env and header values, its arguments, and a URL's user, query and fragment are never kept in
// the model, so no template can render them. Only their names (and an argument count) are shown. A project shows by
// its id, never its checkout path.

// mcpRoles are the roles the runner launches, each with its settings template. Every launch passes
// --strict-mcp-config with an empty --mcp-config (session.go), so no other MCP configuration reaches a session.
var mcpRoles = []string{"task", "task-judge", "planner", "boss"}

// mcpStrict is what every session launch adds; the page states it as the reason a configured server is not loaded.
const mcpStrict = `--strict-mcp-config --mcp-config {"mcpServers":{}}`

// setMCPServer is one configured server, with its secrets already dropped.
type setMCPServer struct {
	Name, Transport, Target string
	Args                    int
	EnvNames, HeaderNames   []string
	From                    string
	Src                     setSrc
	Roles                   []string
	State, Tone             string
}

// setMCPRole is one role: its template and whether its sessions may use claude.ai connectors. Its servers are none:
// every launch is strict with an empty config.
type setMCPRole struct {
	Role, Template string
	Src            setSrc
	Connectors     string // claude.ai connectors: off, on or unknown
	Err            string
}

// setMCP is the model of /settings/mcp.
type setMCP struct {
	Roles   []setMCPRole
	Servers []setMCPServer
	Strict  string
}

// mcpDecl is a server declaration as Claude Code reads it.
type mcpDecl struct {
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	URL     string            `json:"url"`
	Env     map[string]string `json:"env"`
	Headers map[string]string `json:"headers"`
}

// safeURL keeps the scheme, host and path of u: no user, password, query or fragment.
func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(not a URL)"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}

func sortedNames(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// mcpServers turns the mcpServers object of a file into rows, without any value.
func mcpServers(raw json.RawMessage, from string, src setSrc, roles []string) []setMCPServer {
	var decls map[string]mcpDecl
	if len(raw) == 0 || json.Unmarshal(raw, &decls) != nil {
		return nil
	}
	var out []setMCPServer
	for _, name := range func() []string {
		ks := make([]string, 0, len(decls))
		for k := range decls {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return ks
	}() {
		d := decls[name]
		sv := setMCPServer{Name: name, Args: len(d.Args), EnvNames: sortedNames(d.Env), HeaderNames: sortedNames(d.Headers),
			From: from, Src: src, Roles: roles, State: "Not loaded", Tone: "warn"}
		switch {
		case d.URL != "":
			sv.Transport, sv.Target = or(d.Type, "http"), safeURL(d.URL)
		default:
			sv.Transport, sv.Target = or(d.Type, "stdio"), path.Base(filepath.ToSlash(d.Command))
		}
		out = append(out, sv)
	}
	return out
}

// settingsMCP builds the page.
func (s *obsServer) settingsMCP() *setMCP {
	home := s.r.Env.Home
	v := &setMCP{Strict: mcpStrict}
	for _, role := range mcpRoles {
		p := filepath.Join(home, "roles", "hivemill", role+".json.in")
		rr := setMCPRole{Role: role, Template: "roles/hivemill/" + role + ".json.in", Src: srcRepoFile, Connectors: "unknown"}
		if _, err := os.Stat(p); err != nil {
			rr.Src = srcBuiltIn
		}
		b, err := readRoleFile(p)
		var doc struct {
			MCPServers json.RawMessage   `json:"mcpServers"`
			Env        map[string]string `json:"env"`
		}
		if err == nil {
			err = json.Unmarshal(b, &doc)
		}
		if err != nil {
			rr.Err = "The template could not be read."
		} else {
			rr.Connectors = "on"
			if c := strings.ToLower(doc.Env["ENABLE_CLAUDEAI_MCP_SERVERS"]); c == "false" || c == "0" {
				rr.Connectors = "off"
			}
			v.Servers = append(v.Servers, mcpServers(doc.MCPServers, rr.Template, rr.Src, []string{role})...)
		}
		v.Roles = append(v.Roles, rr)
	}
	if sq, ok := s.r.Store.(interface{ Projects() ([]Project, error) }); ok {
		if ps, err := sq.Projects(); err == nil {
			for _, p := range ps {
				if p.RepoPath == "" {
					continue
				}
				b, err := os.ReadFile(filepath.Join(p.RepoPath, ".mcp.json"))
				if err != nil {
					continue
				}
				var doc struct {
					MCPServers json.RawMessage `json:"mcpServers"`
				}
				if json.Unmarshal(b, &doc) != nil {
					continue
				}
				v.Servers = append(v.Servers, mcpServers(doc.MCPServers, "project "+p.ID+": .mcp.json",
					setSrc{"project file", "The project's own .mcp.json"}, []string{"task", "task-judge"})...)
			}
		}
	}
	return v
}

// Names joins names for a cell, or says there are none.
func (sv setMCPServer) Names(ns []string) string {
	if len(ns) == 0 {
		return "none"
	}
	return strings.Join(ns, ", ")
}

// ArgsText is the argument count.
func (sv setMCPServer) ArgsText() string {
	switch sv.Args {
	case 0:
		return "no arguments"
	case 1:
		return "1 argument"
	}
	return strconv.Itoa(sv.Args) + " arguments"
}

// mcpConsole is the GET of /settings/mcp.
func (s *obsServer) mcpConsole(w http.ResponseWriter, req *http.Request, cv *consoleView) {
	cv.Tab = "mcp"
	cv.MCP = s.settingsMCP()
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: connectors", cv), http.StatusOK)
}
