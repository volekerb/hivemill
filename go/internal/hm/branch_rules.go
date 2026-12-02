package hm

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"
)

// A non-strict classic rule alone says nothing about organization/repository
// rulesets. Both observations must permit avoiding a base refresh.
func (r *Runner) protectionNotStrict(repo, base string) bool {
	if !slugRe.MatchString(repo) || base == "" {
		return false
	}
	if r.poll != nil {
		b := r.poll.bases[baseKey(repo, base)]
		if b == nil || !b.ProtectionKnown || !b.NotStrict {
			return false
		}
	} else {
		rc, out, errs := r.Tools.GH("", "api", "repos/"+repo+"/branches/"+url.PathEscape(base)+"/protection", "--jq", ".required_status_checks.strict")
		absent := rc != 0 && strings.Contains(errs, "Branch not protected") && strings.Contains(errs, "HTTP 404")
		if !absent && (rc != 0 || strings.TrimSpace(out) != "false") {
			return false
		}
	}
	return r.rulesNotStrict(repo, base)
}

// Get-rules-for-a-branch returns active effective rules, including organization
// rules. Read every page. Unknown data never authorizes a behind-head merge.
func (r *Runner) rulesNotStrict(repo, base string) bool {
	key := "stale_rules:v1:" + strings.ToLower(repo) + ":" + base
	if f := strings.SplitN(r.Store.Meta(key), " ", 2); len(f) == 2 {
		if at, err := time.Parse(time.RFC3339, f[1]); err == nil && time.Since(at) >= 0 && time.Since(at) < 10*time.Minute {
			return f[0] == "allow"
		}
	}
	rc, out, _ := r.Tools.GH("", "api", "--paginate", "--slurp", "repos/"+repo+"/rules/branches/"+url.PathEscape(base)+"?per_page=100")
	if rc != 0 {
		return false
	}
	var pages [][]struct {
		Type       string `json:"type"`
		Parameters struct {
			Strict *bool `json:"strict_required_status_checks_policy"`
		} `json:"parameters"`
	}
	if json.Unmarshal([]byte(out), &pages) != nil || len(pages) == 0 {
		return false
	}
	allow := true
	for _, page := range pages {
		if page == nil {
			return false
		}
		for _, rule := range page {
			if rule.Type == "" {
				return false
			}
			switch rule.Type {
			case "required_status_checks":
				if rule.Parameters.Strict == nil {
					return false
				}
				allow = allow && !*rule.Parameters.Strict
			case "merge_queue":
				allow = false
			}
		}
	}
	result := "strict"
	if allow {
		result = "allow"
	}
	_ = r.Store.SetMeta(key, result+" "+time.Now().UTC().Format(time.RFC3339))
	return allow
}
