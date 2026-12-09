package backend

import "path/filepath"

// miseConfigDir returns mise's config dir with mise's own precedence:
// $MISE_CONFIG_DIR, else $XDG_CONFIG_HOME/mise, else <home>/.config/mise.
// Relative env values are ignored. It returns "" when no candidate is
// absolute (a relative or empty home with no usable env override).
func miseConfigDir(getenv func(string) string, home string) string {
	return miseDir(getenv, home, "MISE_CONFIG_DIR", "XDG_CONFIG_HOME", ".config")
}

// miseDataDir returns mise's data dir with mise's own precedence:
// $MISE_DATA_DIR, else $XDG_DATA_HOME/mise, else <home>/.local/share/mise.
// Relative env values are ignored. It returns "" when no candidate is
// absolute.
func miseDataDir(getenv func(string) string, home string) string {
	return miseDir(getenv, home, "MISE_DATA_DIR", "XDG_DATA_HOME", filepath.Join(".local", "share"))
}

// miseDir resolves one mise base dir: the mise-specific env var, else
// <xdgEnv>/mise, else <home>/<homeRel>/mise, returning the first absolute
// candidate cleaned, or "".
func miseDir(getenv func(string) string, home, miseEnv, xdgEnv, homeRel string) string {
	if v := getenv(miseEnv); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	if v := getenv(xdgEnv); filepath.IsAbs(v) {
		return filepath.Join(v, "mise")
	}
	if filepath.IsAbs(home) {
		return filepath.Join(home, homeRel, "mise")
	}
	return ""
}
