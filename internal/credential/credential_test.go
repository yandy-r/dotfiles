package credential

import (
	"strings"
	"testing"
)

// fake builds an obviously fake credential: a real prefix and a run of "a".
func fake(prefix string, n int) string { return prefix + strings.Repeat("a", n) }

func TestLooksLikeToken(t *testing.T) {
	tokens := map[string]string{
		"github personal":     fake("ghp_", 36),
		"github oauth":        fake("gho_", 36),
		"github user":         fake("ghu_", 36),
		"github server":       fake("ghs_", 36),
		"github refresh":      fake("ghr_", 36),
		"github fine-grained": fake("github_pat_", 40),
		"gitlab":              fake("glpat-", 20),
		"slack app":           fake("xoxa-", 12),
		"slack bot":           fake("xoxb-", 12),
		"slack user":          fake("xoxp-", 12),
		"slack refresh":       fake("xoxr-", 12),
		"slack session":       fake("xoxs-", 12),
		"sk dash":             fake("sk-", 24),
		"sk underscore":       fake("sk_test_", 24),
		"npm":                 fake("npm_", 36),
		"hugging face":        fake("hf_", 34),
		"xai":                 fake("xai-", 40),
		"groq":                fake("gsk_", 40),
		"google":              fake("AIza", 35),
		"aws":                 "AKIA" + strings.Repeat("A", 16),
		"jwt":                 fake("eyJ", 12) + "." + fake("eyJ", 12),
		"private key":         "-----BEGIN " + "FAKE PRIVATE KEY-----",
	}
	for name, tok := range tokens {
		for _, s := range []string{tok, "use " + tok + " here", "KEY_" + tok, `"` + tok + `"`, "k%3D" + tok, `x\n` + tok} {
			if !LooksLikeToken(s) {
				t.Errorf("%s: LooksLikeToken(%q) = false", name, s)
			}
		}
	}
	// A bare prefix is enough where the prefix alone is distinctive.
	for _, s := range []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "glpat-", "xoxb-"} {
		if !LooksLikeToken(s) {
			t.Errorf("LooksLikeToken(%q) = false", s)
		}
	}
}

func TestLooksLikeToken_LeavesOrdinaryTextAlone(t *testing.T) {
	for _, s := range []string{
		"", "JetBrains Mono", "catppuccin-mocha", "https://example.com/a", "claude-opus-5-6",
		"risk-based-review-guidelines", "task-management-dashboard", "sk-short", "npm_config_registry",
		"hf_home", "xai-grok", "gsk_model", "AIza", "AKIA", "eyJ", "gpt-5.1-codex",
	} {
		if LooksLikeToken(s) {
			t.Errorf("LooksLikeToken(%q) = true", s)
		}
	}
}
