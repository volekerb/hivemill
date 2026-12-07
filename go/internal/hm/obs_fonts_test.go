package hm

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// The bundled fonts: every font-face of app.css names a file this server answers as woff2, with the content security
// policy that lets a page load it, a year-long cache and, in its address, the start of the file's own hash.
func TestObsFontsServed(t *testing.T) {
	t.Parallel()
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	faces := regexp.MustCompile(`@font-face \{ font-family:"(Inter|JetBrains Mono)"; [^}]*font-display:swap; src:url\("(fonts/([a-z0-9-]+\.woff2)\?v=([0-9a-f]{8}))"\) format\("woff2"\); \}`).FindAllStringSubmatch(css, -1)
	if len(faces) != 3 || strings.Count(css, "@font-face") != 3 || len(faces) != len(obsFonts) {
		t.Fatalf("app.css has %d font-face rules that swap and load a bundled woff2, want 3 (and %d files served)", len(faces), len(obsFonts))
	}
	if !strings.HasPrefix(strings.TrimSpace(css[strings.Index(css, "*/")+2:]), "/* Bundled faces") || strings.Index(css, "@font-face") > strings.Index(css, ":root") {
		t.Error("the font-face rules open the stylesheet, before the tokens")
	}
	total := 0
	for _, f := range faces {
		for _, method := range []string{"GET", "HEAD"} {
			req := httptest.NewRequest(method, "/assets/obs/"+f[2], nil)
			req.Host = "127.0.0.1:7461"
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			hdr, b := w.Header(), w.Body.Bytes()
			if w.Code != 200 || hdr.Get("Content-Type") != "font/woff2" || hdr.Get("Cache-Control") != "max-age=31536000, immutable" ||
				hdr.Get("Content-Security-Policy") != obsCSP || hdr.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s %s: %d %v", method, f[2], w.Code, hdr)
			}
			if method == "HEAD" {
				if len(b) != 0 {
					t.Errorf("HEAD %s has a body", f[2])
				}
				continue
			}
			sum := sha256.Sum256(b)
			if !strings.HasPrefix(string(b), "wOF2") || hex.EncodeToString(sum[:])[:8] != f[4] {
				t.Errorf("%s: not woff2, or ?v=%s is not the start of its sha256 %x", f[3], f[4], sum[:4])
			}
			total += len(b)
		}
	}
	if total == 0 || total > 64<<10 {
		t.Errorf("the fonts are %d bytes together, want a Latin subset under 64 KB", total)
	}
	for _, lic := range []string{"OFL-Inter.txt", "OFL-JetBrainsMono.txt"} {
		if b, err := obsFS.ReadFile("assets/obs/fonts/" + lic); err != nil || !strings.Contains(string(b), "SIL OPEN FONT LICENSE Version 1.1") {
			t.Errorf("%s: the licence text ships beside the fonts (%v)", lic, err)
		}
	}
	// Only the three fonts are answered from the folder, and a font is still read-only.
	for _, path := range []string{"/assets/obs/fonts/", "/assets/obs/fonts/OFL-Inter.txt", "/assets/obs/fonts/../app.css", "/assets/obs/fonts/nope.woff2"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.URL.Path, req.Host = path, "127.0.0.1:7461"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s: %d, cache %q, want 404 and no-store", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
	req := httptest.NewRequest("POST", "/assets/obs/"+faces[0][2], nil)
	req.Host = "127.0.0.1:7461"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 405 {
		t.Errorf("POST to a font: %d, want 405", w.Code)
	}
}

// Nothing is loaded from another origin: the stylesheet's only url() are the bundled fonts, and what a page loads
// (stylesheet, image, icon) is a path on this server or inline data. Links a reader may follow are not loads.
func TestObsNoExternalRequests(t *testing.T) {
	t.Parallel()
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	for _, u := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(css, -1) {
		if !strings.HasPrefix(u[1], `"fonts/`) {
			t.Errorf("app.css loads %s", u[1])
		}
	}
	if regexp.MustCompile(`(?i)@import|https?:|url\(\s*["']?//`).MatchString(css) {
		t.Error("app.css names another origin or imports a sheet")
	}
	loads := regexp.MustCompile(`(?i)<(?:link|img|source|iframe|object|embed|video|audio|use|image)\b[^>]*?\s(?:href|src|srcset|data|xlink:href)="([^"]*)"`)
	for _, path := range append([]string{"/task?k=box-a%2FT-101"}, obsShellPages...) {
		code, body := obsGet(t, h, path)
		got := loads.FindAllStringSubmatch(body, -1)
		if code != 200 && code != 404 || len(got) == 0 {
			t.Errorf("%s: %d, %d loads, want at least the stylesheet", path, code, len(got))
		}
		for _, m := range got {
			if u := m[1]; !(strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//")) && !strings.HasPrefix(u, "data:") && !strings.HasPrefix(u, "#") {
				t.Errorf("%s loads %s", path, u)
			}
		}
	}
}
