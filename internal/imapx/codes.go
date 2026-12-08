package imapx

import (
	"regexp"
)

// codeRe matches a standalone 6-digit number, the shape of nearly every
// one-time password sent by mail.
var codeRe = regexp.MustCompile(`(?:^|[^\d])(\d{6})(?:[^\d]|$)`)

// contextRe matches a 6-digit number preceded by a hint word, so the right
// code can be moved to the front of the candidate list.
var contextRe = regexp.MustCompile(`(?i)(?:验证码|校验码|动态码|确认码|code|verification|verify|otp|passcode|pin)[^\d]{0,40}(\d{6})(?:[^\d]|$)`)

// FindCodes extracts candidate verification codes from one or more text
// fragments (subject, plain body, HTML body…). Order: codes that appear next
// to a keyword first, then document order. Obvious non-codes such as 000000
// or 111111 are dropped.
func FindCodes(parts ...string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(code string) {
		if code == "" || seen[code] || !allDigits(code) {
			return
		}
		if len(uniqDigits(code)) <= 1 {
			return // 000000, 111111 …
		}
		seen[code] = true
		out = append(out, code)
	}

	// Keyword-adjacent hits first, in document order.
	for _, p := range parts {
		if p == "" {
			continue
		}
		for _, m := range contextRe.FindAllStringSubmatch(p, -1) {
			add(m[1])
		}
	}
	// Then every standalone 6-digit number.
	for _, p := range parts {
		if p == "" {
			continue
		}
		for _, m := range codeRe.FindAllStringSubmatch(p, -1) {
			add(m[1])
		}
	}
	return out
}

// findCodes is the internal alias used while fetching.
func findCodes(parts ...string) []string { return FindCodes(parts...) }

// FirstCode returns the most likely verification code, or "".
func FirstCode(parts ...string) string {
	codes := FindCodes(parts...)
	if len(codes) == 0 {
		return ""
	}
	return codes[0]
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func uniqDigits(s string) map[rune]struct{} {
	out := make(map[rune]struct{}, len(s))
	for _, r := range s {
		out[r] = struct{}{}
	}
	return out
}
