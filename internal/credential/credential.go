// Package credential recognizes well-known credential shapes. It is the one
// list every export into this public repo checks, so no export knows a shape
// another misses.
package credential

import "regexp"

var tokenRE = regexp.MustCompile(
	// Matched anywhere, even glued to other text. The bare prefixes need no
	// length: a truncated token is still withheld, at the cost of refusing the
	// rare word that contains one ("highs_").
	`gh[pousr]_|github_pat_|glpat-|xox[abprs]-|AKIA[0-9A-Z]{16}|` +
		`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY|` +
		// These prefixes also end ordinary words ("risk-", "shelf_"), so they
		// must start one, and carry a token's worth of characters. A URL escape
		// or a literal \n, \r or \t before the prefix also counts as a start.
		`(?:^|[^A-Za-z0-9]|%[0-9A-Fa-f]{2}|\\[nrt])(?:sk[-_][A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{20,}|hf_[A-Za-z0-9]{20,}|` +
		`xai-[A-Za-z0-9]{20,}|gsk_[A-Za-z0-9]{20,}|AIza[0-9A-Za-z_-]{30,})`)

// LooksLikeToken reports whether s contains a well-known credential shape.
func LooksLikeToken(s string) bool { return tokenRE.MatchString(s) }
