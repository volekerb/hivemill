package hm

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// /settings/keys: the secrets the factory uses, by name only, and the console's own write-only secrets
// (secretstore.go). A value is never rendered, logged or echoed back, not even in part: the form's password input
// never gets a value attribute, an error names the field only, and the audit names the secret. The page needs a
// session to list anything, like Audit.

// secretReaders names, by secret name, the runtime feature that reads a console secret through SecretGet. It is empty:
// no runner code calls SecretGet yet (secretstore.go), so a secret saved on this page has no effect. A feature that
// starts reading one adds its name here, and the page then says which secret it reads.
var secretReaders = map[string]string{}

// noSecretReader is what the page says while nothing reads a stored secret.
const noSecretReader = "nothing reads it yet: saving it has no effect"

// secretReadersLine is the page's one line on who reads the stored secrets.
func secretReadersLine() string {
	if len(secretReaders) == 0 {
		return "No runner reads stored secrets yet, so saving one here has no effect until a feature uses it. " +
			"A name such as GH_TOKEN does not set that variable: gh, alert_cmd, ntfy and the release job still read " +
			"their own sources listed above."
	}
	names := make([]string, 0, len(secretReaders))
	for n := range secretReaders {
		names = append(names, n)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, n := range names {
		parts = append(parts, n+" ("+secretReaders[n]+")")
	}
	return "Read by the runner: " + strings.Join(parts, ", ") + ". Any other stored secret has no effect until a feature uses it."
}

type keyRow struct {
	Name, Use, Source, Changed string
	Set                        bool
	Stored                     bool // a console secret: it can be replaced and deleted here
	Later                      string
}

type keysPage struct {
	Signed     bool
	Store      string // keychain | file
	StoreWhere string
	Factory    []keyRow
	Env        []keyRow
	IOS        []string // projects with a release_cmd
	Stored     []keyRow
	Readers    string // who reads the stored secrets: today, nobody (secretReaders)
	StoreErr   string
	Name       string // the name a failed form entered (never the value)
	NameErr    string
	ValueErr   string
}

// ascEnvNames are the App Store Connect variables the release job and the redaction read (secrets.go).
func ascEnvNames() []string { return append(append([]string{}, ascValueEnvs...), ascPathEnvs...) }

// fileState is a file's presence and change time; never its content.
func fileState(p string) (bool, string) {
	st, err := os.Lstat(p)
	if err != nil {
		return false, ""
	}
	return true, localWhen(st.ModTime())
}

func (s *obsServer) keysPage(signed bool, name string, errs ...string) *keysPage {
	k := &keysPage{Signed: signed, Name: name, Readers: secretReadersLine()}
	if len(errs) > 0 {
		k.NameErr = errs[0]
	}
	if len(errs) > 1 {
		k.ValueErr = errs[1]
	}
	st := NewSecretStore(s.r.Env)
	k.Store = st.Kind()
	if k.Store == "keychain" {
		k.StoreWhere = "the login keychain of this Mac (service \"hivemill\", one item per name)"
	} else {
		k.StoreWhere = "one file per secret in ~/.config/hivemill/secrets (directory 0700, files 0600)"
	}
	if !signed {
		return k
	}
	uh := s.r.Env.UserHome
	// GitHub: the token in the environment, else the gh login file (presence only, never read)
	gh := keyRow{Name: "GitHub token", Use: "gh and git push: pull requests, checks and merges"}
	switch {
	case os.Getenv("GH_TOKEN") != "":
		gh.Set, gh.Source = true, "env GH_TOKEN"
	case os.Getenv("GITHUB_TOKEN") != "":
		gh.Set, gh.Source = true, "env GITHUB_TOKEN"
	default:
		gh.Set, gh.Changed = fileState(filepath.Join(uh, ".config", "gh", "hosts.yml"))
		gh.Source = "gh login file"
	}
	ac := keyRow{Name: "alert_cmd", Use: "the command owner alerts run (Notifications)", Source: s.settingsSource("alert_cmd"),
		Set: strings.TrimSpace(s.r.Store.Cfg("alert_cmd")) != ""}
	nt := keyRow{Name: "ntfy topic", Use: "the private topic the needs-you feed is sent to", Source: "file"}
	nt.Set, nt.Changed = fileState(filepath.Join(uh, ".config", "factory", "ntfy-topic"))
	k.Factory = []keyRow{gh, ac, nt}
	if sq, ok := s.r.Store.(*SQLite); ok {
		if ps, err := sq.Projects(); err == nil {
			for _, p := range ps {
				if c, err := sq.ReleaseCmd(p.ID); err == nil && strings.TrimSpace(c) != "" {
					k.IOS = append(k.IOS, p.ID)
				}
			}
		}
	}
	for _, n := range ascEnvNames() {
		r := keyRow{Name: n, Source: "env", Set: os.Getenv(n) != ""}
		if strings.HasSuffix(n, "_PATH") {
			r.Use = "path of the App Store Connect key file (.p8)"
			if p := os.Getenv(n); p != "" {
				r.Set, r.Changed = fileState(p)
			}
		} else {
			r.Use = "App Store Connect API key (release job)"
		}
		if len(k.IOS) > 0 || r.Set {
			k.Env = append(k.Env, r)
		}
	}
	for _, n := range SecretNames(s.r.Env) {
		in, err := st.Info(n)
		r := keyRow{Name: n, Source: k.Store, Stored: true, Set: in.Set, Use: noSecretReader}
		if by := secretReaders[n]; by != "" {
			r.Use = "read by " + by
		}
		if err != nil {
			k.StoreErr = "The " + k.Store + " did not answer for every secret; the list may be incomplete."
		}
		if !in.Changed.IsZero() {
			r.Changed = localWhen(in.Changed)
		}
		k.Stored = append(k.Stored, r)
	}
	return k
}

// postKeys sets or replaces a secret (op=set), or deletes one after the confirm step (op=delete).
func (s *obsServer) postKeys(w http.ResponseWriter, req *http.Request, sess string) {
	f := req.PostForm
	name := strings.TrimSpace(f.Get("name"))
	switch f.Get("op") {
	case "set":
		value := f.Get("value")
		nerr, verr := "", ""
		if err := CheckSecretName(name); err != nil {
			nerr = err.Error()
		}
		if err := checkSecretValue(value); err != nil {
			verr = err.Error()
		}
		if nerr == "" && verr == "" {
			had, _ := NewSecretStore(s.r.Env).Info(name)
			if err := SetSecret(s.r.Env, name, value, s.now()); err != nil {
				verr = "could not save: " + err.Error()
			} else {
				action := "set"
				if had.Set {
					action = "replaced"
				}
				s.secretAudit(req, name, action)
				settingsDone(w, req, "/settings/keys", "secret-set."+name)
				return
			}
		}
		if CheckSecretName(name) != nil {
			name = "" // never echo a name the page would not accept
		}
		x := &settingsExt{Keys: s.keysPage(true, name, nerr, verr), Err: "Nothing was saved."}
		s.settingsRender(w, req, sess, "keys", "Settings: API keys & secrets", x, http.StatusUnprocessableEntity)
	case "delete":
		if err := CheckSecretName(name); err != nil {
			http.Error(w, "not a secret name", http.StatusBadRequest)
			return
		}
		if f.Get("confirm") != "yes" {
			s.settingsRender(w, req, sess, "keys", "Settings: API keys & secrets", &settingsExt{Confirm: &settingsConfirm{
				Action: "/settings/keys", Verb: "Delete secret " + name, Old: "set", New: "not set", Danger: true, Back: "/settings/keys",
				What: "The value of " + name + " is removed from the " + NewSecretStore(s.r.Env).Kind() +
					". Anything that reads it finds it unset. It cannot be recovered here: to use it again, set it again.",
				Fields: [][2]string{{"op", "delete"}, {"name", name}}}}, http.StatusOK)
			return
		}
		err := DeleteSecret(s.r.Env, name, s.now())
		if err != nil && !errors.Is(err, ErrNoSecret) {
			x := &settingsExt{Keys: s.keysPage(true, ""), Err: "Could not delete " + name + ": " + err.Error()}
			s.settingsRender(w, req, sess, "keys", "Settings: API keys & secrets", x, http.StatusUnprocessableEntity)
			return
		}
		s.secretAudit(req, name, "deleted")
		settingsDone(w, req, "/settings/keys", "secret-deleted."+name)
	default:
		http.Error(w, "op is set or delete", http.StatusBadRequest)
	}
}

// secretAudit writes console.change for a secret: its name and what happened, never a value.
func (s *obsServer) secretAudit(req *http.Request, name, action string) {
	_ = s.r.Log.Emit("console.change", nil, Event{Data: map[string]any{"by": consoleBy, "what": "secret " + name,
		"action": action, "ip": clientIP(req)}})
}
