package hm

import (
	"regexp"
	"strings"
	"unicode"
)

// leadTurnRe is what may not appear in the words before an owner request: a negation, a condition, a hedge, a stop or a
// question can turn the request around ("don't, raise T-1's budget to $25", "if it fails, merge it").
var leadTurnRe = regexp.MustCompile(`(?i)\b(?:don['’]?t|do\s+not|doesn['’]?t|never|not|no|nope|wait|hold|cancel|stop|unless|if|but|instead|later|maybe|undo|revert|without|except|only\s+if)\b|\?`)

// ownerRequestTail finds an owner request at the end of the owner's message, after words that lead in to it ("I typed
// this already raise T-1's budget to $25", "ok so: merge it"). whole is the strict allow-list of the request on its own
// (anchored ^...$). It returns the request (the tail) and whether the message holds one: the whole message is the
// request, or the request starts at a word boundary and the lead-in before it holds nothing in leadTurnRe and no task
// id or dollar amount of its own (callers still check every id and number in the whole message).
func ownerRequestTail(text string, whole *regexp.Regexp) (string, bool) {
	if whole.MatchString(text) {
		return text, true
	}
	rs := []rune(text)
	for i := 1; i < len(rs); i++ {
		if unicode.IsLetter(rs[i-1]) || unicode.IsDigit(rs[i-1]) || !(unicode.IsLetter(rs[i]) || unicode.IsDigit(rs[i])) {
			continue // a request starts at the first letter of a word
		}
		tail := string(rs[i:])
		if !whole.MatchString(tail) {
			continue
		}
		lead := string(rs[:i])
		if leadTurnRe.MatchString(lead) || taskNameRe.MatchString(lead) || strings.Contains(lead, "$") {
			return "", false
		}
		return tail, true
	}
	return "", false
}

// quotesRequest reports whether the boss's quote is the owner's whole message or the whole request within it.
func quotesRequest(quote, message, request string) bool {
	q := normWords(ScrubSecrets(quote))
	return q == normWords(message) || (request != "" && q == normWords(request))
}
