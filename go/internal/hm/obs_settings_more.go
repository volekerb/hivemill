package hm

import (
	"net/http"
	"regexp"
	"strings"
)

// The console's Guardrails, API keys & secrets and Notifications pages (obs_settings_guard.go, obs_settings_keys.go,
// obs_settings_notify.go). console() has checked the origin, the session and the form token before a POST reaches
// settingsMorePost. Each write goes through the CLI's function (Store.SetCfg, AddGuardDeny, SetSecret), is audited as
// console.change (a secret by name only) and redirects 303 with a one-shot flash cookie.

// settingsExt is the part of a /settings page these three pages add to consoleView.
type settingsExt struct {
	Navigation settingsNavigation // shared with the enclosing console view
	Signed     bool
	CSRF       string
	Flash      string
	FlashBad   bool
	Err        string // a form error shown at the top (the field's error shows under the field too)
	Confirm    *settingsConfirm
	Guard      *guardPage
	Keys       *keysPage
	Notify     *notifyPage
}

// settingsConfirm restates a change before it is made: what it is, old and new, and its effect.
type settingsConfirm struct {
	Action, Verb, What string
	Old, New           string
	Danger             bool        // a delete: the button is a danger button
	Fields             [][2]string // the hidden fields posted again with confirm=yes
	Back               string
}

// settingsFlashCookie is the same cookie the Agents and Review pages use (setFlashCookie); each page reads its own codes.
const settingsFlashCookie = setFlashCookie

// settingsFlashRe keeps what a flash cookie may carry: a code and a name.
var settingsFlashRe = regexp.MustCompile(`^[a-z-]{1,24}(\.[A-Za-z0-9_.-]{1,64})?$`)

// settingsDone ends a write: the flash cookie, then 303 to the page.
func settingsDone(w http.ResponseWriter, req *http.Request, page, flash string) {
	if settingsFlashRe.MatchString(flash) {
		http.SetCookie(w, &http.Cookie{Name: settingsFlashCookie, Value: flash, Path: "/settings", MaxAge: 300, HttpOnly: true,
			SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
	}
	settingsRedirect(w, req, page)
}

// takeMoreFlash reads and clears the flash cookie, as its sentence.
func takeMoreFlash(w http.ResponseWriter, req *http.Request) (string, bool) {
	c, err := req.Cookie(settingsFlashCookie)
	if err != nil || !settingsFlashRe.MatchString(c.Value) {
		return "", false
	}
	http.SetCookie(w, &http.Cookie{Name: settingsFlashCookie, Path: "/settings", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
	code, arg, _ := strings.Cut(c.Value, ".")
	switch code {
	case "deny-added":
		return "Deny rule added. Every role's next session renders with it.", false
	case "deny-had":
		return "That deny rule is already in force. Nothing changed.", false
	case "limit-lowered":
		return "Lowered " + arg + ". New runs wait from the next dispatch.", false
	case "limit-tightened":
		return "Saved " + arg + ". New runs wait from the next dispatch.", false
	case "nochange":
		return "Nothing changed.", false
	case "secret-set":
		if by := secretReaders[arg]; by != "" {
			return "Saved the secret " + arg + ". Its value is not shown again. " + by + " reads it.", false
		}
		return "Saved the secret " + arg + ". Its value is not shown again. Nothing reads it yet, so it has no effect until a feature uses it.", false
	case "secret-deleted":
		return "Deleted the secret " + arg + ".", false
	case "secret-missing":
		return "There is no secret " + arg + " to delete.", true
	case "notify-saved":
		if arg == "1" {
			return "Saved 1 change.", false
		}
		return "Saved " + arg + " changes.", false
	}
	return "", false
}

// settingsMoreGet answers GET of the three pages; false for another path.
func (s *obsServer) settingsMoreGet(w http.ResponseWriter, req *http.Request, cv *consoleView) bool {
	var title string
	switch req.URL.Path {
	case "/settings/guardrails":
		cv.Tab, title = "guardrails", "Settings: guardrails"
	case "/settings/keys":
		cv.Tab, title = "keys", "Settings: API keys & secrets"
	case "/settings/notifications":
		cv.Tab, title = "notifications", "Settings: notifications"
	default:
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	x := &settingsExt{Signed: cv.Signed, CSRF: cv.CSRF}
	x.Flash, x.FlashBad = takeMoreFlash(w, req)
	cv.Ext = x
	switch cv.Tab {
	case "guardrails":
		x.Guard = s.guardPage(nil, nil)
	case "keys":
		x.Keys = s.keysPage(cv.Signed, "", "")
	case "notifications":
		x.Notify = s.notifyPage(nil, nil)
	}
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, title, cv), http.StatusOK)
	return true
}

// settingsMorePost answers POST of the three pages; false for another path.
func (s *obsServer) settingsMorePost(w http.ResponseWriter, req *http.Request, sess string) bool {
	switch req.URL.Path {
	case "/settings/guardrails":
		w.Header().Set("Cache-Control", "no-store")
		s.postGuardrails(w, req, sess)
	case "/settings/keys":
		w.Header().Set("Cache-Control", "no-store")
		s.postKeys(w, req, sess)
	case "/settings/notifications":
		w.Header().Set("Cache-Control", "no-store")
		s.postNotify(w, req, sess)
	default:
		return false
	}
	return true
}

// settingsRender renders one of the three pages after a POST: a confirm step or a form with errors.
func (s *obsServer) settingsRender(w http.ResponseWriter, req *http.Request, sess, tab, title string, x *settingsExt, code int) {
	x.Signed, x.CSRF = true, csrfToken(sess)
	cv := &consoleView{Tab: tab, Signed: true, CSRF: x.CSRF, Ext: x}
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, title, cv), code)
}

// settingsSource is where a config value comes from: "config" when set in the DB, else "default".
func (s *obsServer) settingsSource(key string) string {
	if st, ok := s.r.Store.(interface{ CfgStored(string) (string, bool) }); ok {
		if _, set := st.CfgStored(key); set {
			return "config"
		}
		return "default"
	}
	if strings.TrimSpace(s.r.Store.Cfg(key)) != Defaults[key] {
		return "config"
	}
	return "default"
}
