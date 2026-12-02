package guard

import "testing"

func FuzzMaskCasePatterns(f *testing.F) {
	for _, seed := range []string{argLoop, "case x in *) sudo id ;; esac", "case x in $(sudo id)) : ;; esac", "case x in é) : ;; esac", "case x in\n*) :\nesac", "case x in '\xff') : ;; esac"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 65536 {
			t.Skip()
		}
		got := MaskCasePatterns(text)
		if got == text {
			return
		}
		before, after := []rune(text), []rune(got)
		if len(before) != len(after) {
			t.Fatal("mask changed rune count")
		}
		for i, old := range before {
			if old == after[i] {
				continue
			}
			if old == '\n' || old == '$' || old == '`' || (after[i] != ' ' && !(old == ')' && after[i] == ';')) {
				t.Fatalf("mask changed executable expansion, newline or non-pattern syntax at %d: %q -> %q", i, old, after[i])
			}
		}
	})
}
