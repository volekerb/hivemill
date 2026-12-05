package hm

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Sign-in for the obs console (docs/adr/0010-obs-console-writes.md). `hivemill console login` writes a one-time
// link token; opening the link trades it for a session cookie. Both live hashed in one small file under
// state/hivemill/console (0600), never in factory.db, so the CLI and the server (two processes) share them under a
// file lock. The pages stay readable without a session; only /settings/* and /act/* use it.

const (
	consoleLoginTTL   = 10 * time.Minute
	consoleSessionTTL = 12 * time.Hour
	consoleCookie     = "hm_console"
	// consoleFormCookie carries a session's form token (csrfToken) to every page, so Home can show its forms. It is
	// not the session: a POST still needs the session cookie, which only /settings and /act receive.
	consoleFormCookie = "hm_console_form"
)

// consolePaths are the paths the session cookie is scoped to: the read-only pages never receive it.
var consolePaths = []string{"/settings", "/act"}

// ErrConsoleLogin is a link token that is unknown, used or expired.
var ErrConsoleLogin = errors.New("this sign-in link is used or expired")

type consoleToken struct {
	Hash    string    `json:"hash"` // sha256 of the token, hex
	Expires time.Time `json:"expires"`
	Form    string    `json:"form,omitempty"` // a session's: sha256 of its form token, hex (validForm)
}

type consoleState struct {
	Logins   []consoleToken `json:"logins"`
	Sessions []consoleToken `json:"sessions"`
}

// ConsoleDir holds the console's sign-in state.
func ConsoleDir(e Env) string { return filepath.Join(e.StateDir(), "console") }

func tokenHash(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// consoleUpdate runs fn on the state file under an exclusive lock and writes the state back when fn says so.
func consoleUpdate(dir string, fn func(*consoleState) bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	f, err := os.OpenFile(filepath.Join(dir, "sessions.json"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	var st consoleState
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &st); err != nil {
			st = consoleState{} // a damaged file signs everyone out; it never lets anyone in
		}
	}
	if !fn(&st) {
		return nil
	}
	out, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err = f.WriteAt(out, 0)
	return err
}

func pruneTokens(ts []consoleToken, now time.Time) []consoleToken {
	out := ts[:0]
	for _, t := range ts {
		if now.Before(t.Expires) {
			out = append(out, t)
		}
	}
	return out
}

// ConsoleLogin makes a one-time sign-in token, valid for 10 minutes. Only its hash is stored.
func ConsoleLogin(e Env, now time.Time) (string, error) {
	tok, err := newToken()
	if err != nil {
		return "", err
	}
	err = consoleUpdate(ConsoleDir(e), func(st *consoleState) bool {
		st.Logins = append(pruneTokens(st.Logins, now), consoleToken{Hash: tokenHash(tok), Expires: now.Add(consoleLoginTTL)})
		st.Sessions = pruneTokens(st.Sessions, now)
		return true
	})
	return tok, err
}

// ConsoleLogout revokes every session and every unused sign-in link; it returns how many sessions were open.
func ConsoleLogout(e Env, now time.Time) (int, error) {
	n := 0
	err := consoleUpdate(ConsoleDir(e), func(st *consoleState) bool {
		n = len(pruneTokens(st.Sessions, now))
		st.Logins, st.Sessions = nil, nil
		return true
	})
	return n, err
}

// consumeLogin trades a link token for a new session. The token is gone after the first try, good or not expired.
func consumeLogin(dir, tok string, now time.Time) (string, error) {
	sess, err := newToken()
	if err != nil {
		return "", err
	}
	ok := false
	h := tokenHash(tok)
	err = consoleUpdate(dir, func(st *consoleState) bool {
		st.Logins = pruneTokens(st.Logins, now)
		for i, t := range st.Logins {
			if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(h)) == 1 {
				st.Logins = append(st.Logins[:i], st.Logins[i+1:]...)
				ok = true
				break
			}
		}
		if ok {
			st.Sessions = append(pruneTokens(st.Sessions, now), consoleToken{Hash: tokenHash(sess), Expires: now.Add(consoleSessionTTL),
				Form: tokenHash(csrfToken(sess))})
		}
		return true
	})
	if err != nil {
		return "", err
	}
	if !ok || tok == "" {
		return "", ErrConsoleLogin
	}
	return sess, nil
}

// validSession reports whether raw is an open session.
func validSession(dir, raw string, now time.Time) bool {
	if raw == "" {
		return false
	}
	h, ok := tokenHash(raw), false
	_ = consoleUpdate(dir, func(st *consoleState) bool {
		for _, t := range st.Sessions {
			if now.Before(t.Expires) && subtle.ConstantTimeCompare([]byte(t.Hash), []byte(h)) == 1 {
				ok = true
			}
		}
		return false
	})
	return ok
}

// validForm reports whether tok is the form token of an open session: how a page outside /settings and /act, which
// never sees the session, knows the reader is signed in.
func validForm(dir, tok string, now time.Time) bool {
	if len(tok) != 64 {
		return false
	}
	h, ok := tokenHash(tok), false
	_ = consoleUpdate(dir, func(st *consoleState) bool {
		for _, t := range st.Sessions {
			if t.Form != "" && now.Before(t.Expires) && subtle.ConstantTimeCompare([]byte(t.Form), []byte(h)) == 1 {
				ok = true
			}
		}
		return false
	})
	return ok
}

// endSession revokes one session (the page's Sign out).
func endSession(dir, raw string) {
	h := tokenHash(raw)
	_ = consoleUpdate(dir, func(st *consoleState) bool {
		out := st.Sessions[:0]
		for _, t := range st.Sessions {
			if t.Hash != h {
				out = append(out, t)
			}
		}
		st.Sessions = out
		return true
	})
}

// csrfToken is the form token of a session: derived from the cookie, so nothing more is stored.
func csrfToken(sess string) string {
	m := hmac.New(sha256.New, []byte(sess))
	m.Write([]byte("hivemill console csrf"))
	return hex.EncodeToString(m.Sum(nil))
}

func csrfOK(sess, got string) bool {
	return sess != "" && got != "" && hmac.Equal([]byte(csrfToken(sess)), []byte(got))
}

// sameOrigin accepts a write only from a page of this server: Sec-Fetch-Site, when sent, says same-origin, and the
// Origin (else the Referer) is this scheme and Host. "null" and a missing pair are refused.
func sameOrigin(req *http.Request) bool {
	if sfs := req.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" {
		return false
	}
	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}
	want := scheme + "://" + req.Host
	if o := req.Header.Get("Origin"); o != "" {
		return o == want
	}
	ref := req.Header.Get("Referer")
	return ref != "" && (ref == want || strings.HasPrefix(ref, want+"/"))
}

// setSessionCookies writes the session cookie once per console path (a cookie carries one Path); max < 0 clears.
func setSessionCookies(w http.ResponseWriter, req *http.Request, val string, max int) {
	for _, p := range consolePaths {
		http.SetCookie(w, &http.Cookie{Name: consoleCookie, Value: val, Path: p, MaxAge: max, HttpOnly: true,
			SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
	}
	form := ""
	if val != "" {
		form = csrfToken(val)
	}
	http.SetCookie(w, &http.Cookie{Name: consoleFormCookie, Value: form, Path: "/", MaxAge: max, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: req.TLS != nil})
}

// formTokenOf is the form token a page outside the console received ("" when none).
func formTokenOf(req *http.Request) string {
	c, err := req.Cookie(consoleFormCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func sessionOf(req *http.Request) string {
	c, err := req.Cookie(consoleCookie)
	if err != nil {
		return ""
	}
	return c.Value
}
