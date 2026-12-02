package cdp

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// TestBrowserPin checks the recorded browser release pin after retirement of the Python screenshot tool.
func TestBrowserPin(t *testing.T) {
	data, err := os.ReadFile("testdata/screenshots_pins.txt")
	if err != nil {
		t.Fatalf("cannot read recorded browser pins: %v", err)
	}
	grab := func(name string) string {
		m := regexp.MustCompile(`(?m)^` + name + ` = "?([0-9a-f.]+)"?$`).FindSubmatch(data)
		if m == nil {
			t.Fatalf("no %s constant in recorded browser pins", name)
		}
		return string(m[1])
	}
	if v := grab("VERSION"); v != BrowserVersion {
		t.Errorf("VERSION: recorded %s, browser pin %s", v, BrowserVersion)
	}
	if s := grab("SIZE"); s != strconv.Itoa(browserSize) {
		t.Errorf("SIZE: recorded %s, browser pin %d", s, browserSize)
	}
	if h := grab("SHA256"); h != browserSHA256 {
		t.Errorf("SHA256: recorded %s, browser pin %s", h, browserSHA256)
	}
}

func TestVerifyZipRefusesBadArchive(t *testing.T) {
	p := t.TempDir() + "/x.zip"
	if err := os.WriteFile(p, []byte("not the pinned archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := verifyZip(p)
	ee, ok := err.(*ExitError)
	if !ok || ee.Code != 3 {
		t.Fatalf("a wrong-size zip must be refused with exit 3, got %v", err)
	}
}
