package sysconfig

import "strings"

// normalizeLocale canonicalizes a locale string for comparison: it lowercases,
// strips all whitespace, and treats "utf-8" == "utf8", so
// "en_us.utf-8" == "en_US.UTF-8". This mirrors the case/hyphen-insensitive
// matching common/exports.sh:locale_exists performs (see WS-SHELL / ADR-14,
// which fixed the shell side to collapse the codeset separator the same way).
func normalizeLocale(s string) string {
	n := strings.ToLower(s)
	n = strings.Join(strings.Fields(n), "")
	n = strings.ReplaceAll(n, "utf-8", "utf8")
	return n
}

// localeAvailable reports whether target appears (normalized) in the output of
// `locale -a`.
func localeAvailable(out []byte, target string) bool {
	want := normalizeLocale(target)
	if want == "" {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if normalizeLocale(line) == want {
			return true
		}
	}
	return false
}

// isBuiltinLocale reports whether s is a built-in locale (C, C.UTF-8, or
// POSIX) that never needs generating via locale-gen.
func isBuiltinLocale(s string) bool {
	switch normalizeLocale(s) {
	case "c", "c.utf8", "posix":
		return true
	default:
		return false
	}
}

// resolveLocale picks the best AVAILABLE locale to fall back to when the
// requested locale cannot be honored, using the precedence
// requested → en_US.UTF-8 → C.UTF-8 → C, mirroring the fallback precedence of
// common/exports.sh's pick_dotfiles_locale. C is the always-available last
// resort.
func resolveLocale(requested string, avail []byte) string {
	for _, candidate := range []string{requested, "en_US.UTF-8", "C.UTF-8"} {
		if candidate != "" && localeAvailable(avail, candidate) {
			return candidate
		}
	}
	return "C"
}

// uncommentLocaleGen returns content with the commented "#<target> <charset>"
// line in an /etc/locale.gen body uncommented, plus whether a change was made.
// Arch's /etc/locale.gen ships locale lines commented out; locale-gen only
// generates uncommented entries. Matching is normalized on the locale name.
//
// Only real entries are candidates: a single "#", then at most one space, then
// exactly "<locale> <charset>". Arch writes entries as "#en_US.UTF-8 UTF-8"
// and Debian as "# en_US.UTF-8 UTF-8"; Arch's header examples
// ("#  en_US.UTF-8 UTF-8", two spaces) never match (YAN-1333). The unspaced
// form wins over the spaced one, and only the first entry of that form is
// uncommented, so the file never gains a duplicate active line. When target
// is already active the file is left alone.
func uncommentLocaleGen(content []byte, target string) ([]byte, bool) {
	want := normalizeLocale(target)
	if want == "" {
		return content, false
	}
	lines := strings.Split(string(content), "\n")

	// best[n] is the first line commented as "#" + n spaces + entry.
	best := [2]int{-1, -1}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#") {
			if fields := strings.Fields(trimmed); len(fields) >= 1 && normalizeLocale(fields[0]) == want {
				return content, false // already active
			}
			continue
		}
		rest := trimmed[1:]
		spaces := 0
		if strings.HasPrefix(rest, " ") {
			spaces = 1
			rest = rest[1:]
		}
		if rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '#' {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 2 && normalizeLocale(fields[0]) == want && best[spaces] < 0 {
			best[spaces] = i
		}
	}

	for _, i := range best {
		if i >= 0 {
			lines[i] = strings.TrimSpace(strings.TrimSpace(lines[i])[1:])
			return []byte(strings.Join(lines, "\n")), true
		}
	}
	return content, false
}

// langpackFor returns the Fedora/RHEL glibc langpack package name for locale
// ("de_DE.UTF-8" -> "glibc-langpack-de"), or "" when locale has no language
// prefix or is a built-in (C / C.UTF-8 / POSIX) that needs no package.
func langpackFor(locale string) string {
	if isBuiltinLocale(locale) {
		return ""
	}
	n := normalizeLocale(locale)
	lang := n
	if i := strings.IndexAny(lang, "_.@"); i >= 0 {
		lang = lang[:i]
	}
	if lang == "" {
		return ""
	}
	for _, ch := range lang {
		if ch < 'a' || ch > 'z' {
			return ""
		}
	}
	return "glibc-langpack-" + lang
}
