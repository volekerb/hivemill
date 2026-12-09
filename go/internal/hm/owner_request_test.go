package hm

import (
	"regexp"
	"testing"
)

func TestOwnerRequestTail(t *testing.T) {
	for _, c := range []struct {
		re   *regexp.Regexp
		text string
		want string // "" = refused
	}{
		{taskBudgetWordsRe, "raise T-0070's budget to $70", "raise T-0070's budget to $70"},
		{taskBudgetWordsRe, "I typed this already raise T-0070's budget to $70", "raise T-0070's budget to $70"},
		{taskBudgetWordsRe, "I typed this already. raise T-0070's budget to $70", "raise T-0070's budget to $70"},
		{taskBudgetWordsRe, "no wait raise T-0070's budget to $70", ""},
		{taskBudgetWordsRe, "don't raise T-0070's budget to $70", ""},
		{taskBudgetWordsRe, "if the judge passes, raise T-0070's budget to $70", ""},
		{taskBudgetWordsRe, "is it ok? raise T-0070's budget to $70", ""},
		{taskBudgetWordsRe, "T-0071 first, then raise T-0070's budget to $70", ""},
		{taskBudgetWordsRe, "not $90: raise T-0070's budget to $70", ""},
		{taskBudgetWordsRe, "$90 is too much, raise T-0070's budget to $70", ""},
		{taskBudgetWordsRe, "raise T-0070's budget to $70 but not now", ""},
		{mergeMessageRe, "I typed this already: merge it", "merge it"},
		{mergeMessageRe, "2 yes 3 do it merge it", "merge it"},
		{mergeMessageRe, "wait, merge it", ""},
		{mergeMessageRe, "do not merge it", ""},
		{gateRetryRe, "I typed this already gate retry T-2381", "gate retry T-2381"},
		{gateRetryRe, "never gate retry T-2381", ""},
	} {
		got, ok := ownerRequestTail(c.text, c.re)
		if (c.want == "") == ok || got != c.want {
			t.Errorf("%q: got %q %v, want %q", c.text, got, ok, c.want)
		}
	}
}
