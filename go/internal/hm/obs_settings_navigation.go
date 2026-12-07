package hm

import (
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// settingsNavigation is reading context, carried in action URLs rather than
// mutation bodies. It never supplies a setting, credential or return path.
type settingsNavigation struct{ values url.Values }

func settingsNavigationFrom(q url.Values) settingsNavigation {
	n := settingsNavigation{values: url.Values{}}
	if len(q["project"]) == 1 && q.Get("project") != "" {
		n.values.Set("project", q.Get("project"))
	}
	if rng, err := parseObsRange(q); err == nil && rng.Custom() {
		n.values.Set("from", rng.From)
		n.values.Set("to", rng.To)
	} else if len(q["days"]) == 1 {
		if days, err := strconv.Atoi(q.Get("days")); err == nil && days > 0 && days <= 3650 {
			n.values.Set("days", strconv.Itoa(days))
		}
	}
	if len(q["theme"]) == 1 {
		switch theme := q.Get("theme"); theme {
		case "light", "dark", "auto":
			n.values.Set("theme", theme)
		}
	}
	return n
}

// Q accepts only a server-selected Settings destination. Its own query and
// fragment (saved count, role/group anchor) take precedence over context.
func (n settingsNavigation) Q(target string) string {
	u, err := url.Parse(target)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/settings/") || path.Clean(u.Path) != u.Path || strings.ContainsAny(u.Path, "\\\r\n\x00") {
		return "/settings/limits"
	}
	q := u.Query()
	for key, values := range n.values {
		if _, exists := q[key]; !exists {
			q[key] = values
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func settingsRedirect(w http.ResponseWriter, req *http.Request, target string) {
	http.Redirect(w, req, settingsNavigationFrom(req.URL.Query()).Q(target), http.StatusSeeOther)
}
