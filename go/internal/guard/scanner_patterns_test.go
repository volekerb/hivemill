package guard

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestScannerNetworkPatternBoundaries(t *testing.T) {
	sc := newCIScanner(nil, false)
	cases := []struct {
		parts []string
		id    string
	}{
		{[]string{"10", "1", "2", "3"}, "rfc1918"}, {[]string{"172", "16", "0", "1"}, "rfc1918"}, {[]string{"172", "31", "255", "9"}, "rfc1918"}, {[]string{"192", "168", "1", "1"}, "rfc1918"},
		{[]string{"v10", "0", "0"}, ""}, {[]string{"10", "0", "0", "256"}, ""}, {[]string{"172", "32", "0", "1"}, ""}, {[]string{"172", "15", "0", "1"}, ""}, {[]string{"110", "1", "2", "3"}, ""}, {[]string{"1", "10", "1", "2", "3"}, ""},
		{[]string{"100", "64", "0", "1"}, "cgnat"}, {[]string{"100", "100", "5", "5"}, "cgnat"}, {[]string{"100", "127", "255", "255"}, "cgnat"},
		{[]string{"100", "63", "0", "1"}, ""}, {[]string{"100", "128", "0", "1"}, ""}, {[]string{"100", "64", "0"}, ""}, {[]string{"100", "64", "0", "300"}, ""},
		{[]string{"192", "168", "999", "1"}, ""}, {[]string{"192", "168", "1", "20"}, "rfc1918"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			addr := strings.Join(c.parts, ".")
			hits := sc.scanLine("host " + addr)
			if c.id == "" {
				if len(hits) != 0 {
					t.Fatalf("unexpected hits: %v", hits)
				}
				return
			}
			if len(hits) != 1 || hits[0].id != c.id || strings.Contains(hits[0].masked, addr) {
				t.Fatalf("hits: %v", hits)
			}
		})
	}
}

func TestScannerCredentialPatternBoundaries(t *testing.T) {
	sc := newCIScanner(nil, false)
	check := func(body, want, absent, secret string, exact bool) {
		t.Helper()
		hits := sc.scanLine(body)
		found := false
		for _, h := range hits {
			if h.id == want {
				found = true
			}
			if absent != "" && h.id == absent {
				t.Fatalf("unexpected %s in %v", absent, hits)
			}
			if secret != "" && strings.Contains(h.masked, secret) {
				t.Fatal("value was not masked")
			}
		}
		if want != "" && !found {
			t.Fatalf("missing %s: %v", want, hits)
		}
		if exact && ((want == "" && len(hits) != 0) || (want != "" && len(hits) != 1)) {
			t.Fatalf("unexpected hit count: %v", hits)
		}
	}
	gho := "gh" + "o_" + strings.Repeat("A1b2C3d4E5", 3) + "A1b2C3"
	check("t="+gho, "github-token", "", gho, true)
	railway := "rw" + "Tok" + "A1b2C3d4E5F6g7"
	for _, body := range []string{"RAILWAY_" + "TOKEN=" + railway, "export RAILWAY_API_" + "TOKEN: '" + railway + "'"} {
		check(body, "railway-token", "", railway, false)
	}
	for _, value := range []string{"short", "<your-railway-token-here>", "${RAILWAY_TOKEN_FROM_CI}"} {
		check("RAILWAY_"+"TOKEN="+value, "", "", "", true)
	}
	uuid := "12345678-" + "abcd-4abc-8abc-" + "0123456789ab"
	for _, prefix := range []string{"Railway id ", "RAILWAY id "} {
		check(prefix+uuid, "railway-token", "", uuid, true)
	}
	check("session id "+uuid, "", "", "", true)
	oauth := "Ab1" + "Cd2Ef3Gh4Ij5Kl6Mn7Op"
	for _, key := range []string{"client_secret", "refresh_token", "access_token"} {
		check(key+" = \""+oauth+"\"", "oauth-secret", "", oauth, false)
	}
	check("access_"+"token = abc123", "", "oauth-secret", "", false)
	check("access_"+"token_url = "+oauth, "", "oauth-secret", "", false)
	value := "Zx9" + "Qw8Er7Ty6Ui5Op4"
	for _, key := range []string{"db_password", "API_KEY", "my-api-key", "private_key", "SESSION_SECRET"} {
		check(key+"="+value, "generic-secret", "", value, false)
	}
	for _, body := range []string{"password=<a-long-placeholder-value>", "token=${SOME_LONG_VARIABLE_NAME}", "token=$SOME_LONG_VARIABLE_NAME", "api_key=xxxxxxxxxxxxxxxxxxxx", "secret=changeme-changeme-x", "token=example-example-ex", "password=dummy-dummy-dummy", "secret=test-value-long-enough", "password=short", "name=" + value, "tokens = api.session_tokens_for_everyone"} {
		check(body, "", "", "", true)
	}
	longValue := strings.Repeat("q7Lm2Xz9", 3)
	check("MY_APP_SERVICE_API"+"_TOKEN = "+longValue, "generic-secret", "", longValue, false)
}

func TestScannerLongWordBoundedInput(t *testing.T) {
	sc := newCIScanner(nil, false)
	start := time.Now()
	hits := sc.scanLine(strings.Repeat("a", 20000))
	elapsed := time.Since(start)
	if elapsed >= 2*time.Second || len(hits) != 0 {
		t.Fatalf("scan took %s, hits %v", elapsed, hits)
	}
}
