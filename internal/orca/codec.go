package orca

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Doc is a decoded JSON object. Numbers stay json.Number so a payload's
// integers and floats round-trip byte-exactly through export and apply.
type Doc = map[string]any

// DecodeDoc parses a JSON object, keeping numbers as json.Number. A non-object
// root or trailing data is an error.
func DecodeDoc(data []byte) (Doc, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc Doc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode JSON object: %w", err)
	}
	if doc == nil {
		return nil, errors.New("decode JSON object: root is null, want an object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode JSON object: trailing data after the root object")
	}
	return doc, nil
}

// EncodeCompact renders v as compact JSON with sorted keys and no HTML
// escaping: the form apply writes into a payload row.
func EncodeCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// EncodeIndented renders v as two-space indented JSON with sorted keys and a
// trailing newline: the form export writes into orca/files/.
func EncodeIndented(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// equalJSON reports whether two decoded values encode identically. Map keys
// encode sorted, so key order never counts as a difference.
func equalJSON(a, b any) bool {
	ea, errA := EncodeCompact(a)
	eb, errB := EncodeCompact(b)
	return errA == nil && errB == nil && bytes.Equal(ea, eb)
}

// Entry is one classified key path of a document.
type Entry struct {
	Path  string
	Class Class
	Value any
}

// Flatten classifies every key path of doc under d's rules: one entry per
// top-level key, except a Split parent holding an object, which yields one
// entry per child ("notifications.enabled"). Entries are sorted by path.
//
// A key that itself contains a dot is always ClassUnmanaged: its path would be
// ambiguous with a Split child, so export never writes it and apply refuses it.
func (d Domain) Flatten(doc Doc) []Entry {
	var out []Entry
	classify := func(p string, segments ...string) Class {
		for _, s := range segments {
			if strings.Contains(s, ".") {
				return ClassUnmanaged
			}
		}
		return d.Classify(p)
	}
	for k, v := range doc {
		if child, ok := v.(map[string]any); ok && slices.Contains(d.Split, k) {
			for ck, cv := range child {
				p := k + "." + ck
				out = append(out, Entry{Path: p, Class: classify(p, ck), Value: cv})
			}
			continue
		}
		out = append(out, Entry{Path: k, Class: classify(k, k), Value: v})
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Classify returns the class of the first rule matching keyPath, or
// ClassUnmanaged. A malformed pattern never matches (the golden test rejects
// one before it ships).
func (d Domain) Classify(keyPath string) Class {
	for _, r := range d.Rules {
		if ok, err := path.Match(r.Pattern, keyPath); err == nil && ok {
			return r.Class
		}
	}
	return ClassUnmanaged
}

// Withheld is a managed key export left out because its value looks unsafe
// to commit.
type Withheld struct {
	Path   string
	Reason string
}

// Filter returns the managed subset of a live document in export form: only
// ClassSync and ClassPath entries, path values with $HOME rewritten to "~".
// Split parents are rebuilt as objects holding just their managed children.
//
// A value-level guard backs up the key table, whose sync rules are prefix
// globs a future Orca key can fall under: any managed entry holding a string
// that embeds URL credentials or looks like a token, or (for sync keys) an
// absolute path under $HOME, is withheld and reported instead of exported.
func (d Domain) Filter(live Doc, home string) (Doc, []Withheld) {
	out := Doc{}
	var withheld []Withheld
	for _, e := range d.Flatten(live) {
		if !e.Class.Managed() {
			continue
		}
		v, _ := d.splitHostItems(e.Path, e.Value)
		if e.Class == ClassPath {
			v = collapseHome(v, home)
		}
		if e.Class == ClassPath {
			if str, ok := v.(string); ok && str != "" && !strings.HasPrefix(str, "~") {
				withheld = append(withheld, Withheld{Path: e.Path, Reason: "path outside $HOME is not portable"})
				continue
			}
		}
		if reason := unsafeValue(v, home, e.Class == ClassSync); reason != "" {
			withheld = append(withheld, Withheld{Path: e.Path, Reason: reason})
			continue
		}
		setPath(out, e.Path, v)
	}
	return out, withheld
}

var (
	urlUserinfoRE = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)
	assignRE      = regexp.MustCompile(`(?i)(token|secret|passw|api[_-]?key|authorization|bearer)\s*[=:]`)
	tokenRE       = regexp.MustCompile(`(ghp_|gho_|ghs_|github_pat_|glpat-|xox[abprs]-|sk-[A-Za-z0-9_-]{16,}|` +
		`AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY)`)
)

// unsafeValue returns why a value must not be committed, or "". Map keys are
// checked as well as values: synced maps can be keyed by paths or IDs.
func unsafeValue(v any, home string, checkHome bool) string {
	switch t := v.(type) {
	case string:
		return unsafeString(t, home, checkHome)
	case map[string]any:
		for k, cv := range t {
			if r := unsafeString(k, home, checkHome); r != "" {
				return r
			}
			if r := unsafeValue(cv, home, checkHome); r != "" {
				return r
			}
		}
	case []any:
		for _, cv := range t {
			if r := unsafeValue(cv, home, checkHome); r != "" {
				return r
			}
		}
	}
	return ""
}

func unsafeString(s, home string, checkHome bool) string {
	switch {
	case urlUserinfoRE.MatchString(s):
		return "embeds URL credentials"
	case tokenRE.MatchString(s), assignRE.MatchString(s):
		return "looks like a credential"
	case checkHome && containsHomePath(s, home):
		return "contains a $HOME path (classify the key as path or local)"
	}
	return ""
}

// containsHomePath reports whether s mentions home as a whole path: followed
// by "/", the end of the string, or a non-path character.
func containsHomePath(s, home string) bool {
	home = strings.TrimSuffix(home, "/")
	if home == "" {
		return false
	}
	for i := strings.Index(s, home); i >= 0; {
		end := i + len(home)
		if end == len(s) || !isPathChar(s[end]) || s[end] == '/' {
			return true
		}
		next := strings.Index(s[end:], home)
		if next < 0 {
			break
		}
		i = end + next
	}
	return false
}

func isPathChar(c byte) bool {
	return c == '/' || c == '.' || c == '_' || c == '-' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// Merge applies a repo document onto a live one per key and returns the
// merged copy plus the key paths it changed. Live keys the repo does not name
// are kept untouched. A repo key that is not managed is an error, and so is
// any secret: the repo file is hand-editable, and apply must never become a
// way to plant credentials or machine state.
func (d Domain) Merge(live, repo Doc, home string) (Doc, []string, error) {
	merged, err := cloneDoc(live)
	if err != nil {
		return nil, nil, err
	}
	var changed []string
	for _, e := range d.Flatten(repo) {
		if !e.Class.Managed() {
			return nil, nil, &UnmanagedKeyError{Domain: d.Name, Key: e.Path, Class: e.Class}
		}
		v := e.Value
		cur, present := getPath(merged, e.Path)
		if e.Class == ClassPath {
			// Compare in export form: a live "~" and a live "/home/u" both
			// export as "~", so either already matches a repo "~" and is kept
			// as Orca wrote it.
			if present && equalJSON(collapseHome(cur, home), v) {
				continue
			}
			v = expandHome(v, home)
		}
		v, _ = d.splitHostItems(e.Path, v)
		portable, hostItems := d.splitHostItems(e.Path, cur)
		if present && equalJSON(portable, v) {
			continue
		}
		if items, ok := v.([]any); ok {
			// Not slices.Concat: it turns an empty result into nil, written as null.
			v = append(items, hostItems...)
		}
		setPath(merged, e.Path, v)
		changed = append(changed, e.Path)
	}
	return merged, changed, nil
}

// splitHostItems separates an array value into the part that syncs and the
// elements d.HostItems says Orca generates on this host. Any other value comes
// back unchanged with no host items.
func (d Domain) splitHostItems(keyPath string, v any) (any, []any) {
	ids := d.HostItems[keyPath]
	items, ok := v.([]any)
	if len(ids) == 0 || !ok {
		return v, nil
	}
	portable, host := []any{}, []any(nil)
	for _, it := range items {
		obj, _ := it.(map[string]any)
		if id, ok := obj["id"].(string); ok && slices.Contains(ids, id) {
			host = append(host, it)
			continue
		}
		portable = append(portable, it)
	}
	return portable, host
}

// UnmanagedKeyError reports a repo file key apply refuses to write.
type UnmanagedKeyError struct {
	Domain string
	Key    string
	Class  Class
}

func (e *UnmanagedKeyError) Error() string {
	return fmt.Sprintf("orca: %s.json key %q is %s, not a managed preference; remove it from the repo file",
		e.Domain, e.Key, e.Class)
}

func getPath(doc Doc, keyPath string) (any, bool) {
	parent, child, split := strings.Cut(keyPath, ".")
	v, ok := doc[parent]
	if !split || !ok {
		return v, ok
	}
	obj, isObj := v.(map[string]any)
	if !isObj {
		return nil, false
	}
	cv, ok := obj[child]
	return cv, ok
}

// setPath sets a top-level key or a "parent.child" key, creating the parent
// object, or replacing a non-object parent, as needed. Key paths come from
// Flatten, so a dot means a Split parent: top-level keys never hold one.
func setPath(doc Doc, keyPath string, v any) {
	parent, child, split := strings.Cut(keyPath, ".")
	if !split {
		doc[parent] = v
		return
	}
	obj, ok := doc[parent].(map[string]any)
	if !ok {
		obj = map[string]any{}
		doc[parent] = obj
	}
	obj[child] = v
}

// cloneDoc deep-copies a document through its JSON form, so Merge never
// mutates the caller's live document.
func cloneDoc(doc Doc) (Doc, error) {
	data, err := EncodeCompact(doc)
	if err != nil {
		return nil, err
	}
	return DecodeDoc(data)
}

// collapseHome rewrites a string value that is $HOME or under it to "~" form.
// Other values pass through.
func collapseHome(v any, home string) any {
	s, ok := v.(string)
	if !ok || home == "" || home == "/" {
		return v
	}
	if s == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(s, strings.TrimSuffix(home, "/")+"/"); ok {
		return "~/" + rest
	}
	return v
}

// expandHome is collapseHome's inverse: "~" and "~/..." become absolute.
func expandHome(v any, home string) any {
	s, ok := v.(string)
	if !ok || home == "" {
		return v
	}
	if s == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		return strings.TrimSuffix(home, "/") + "/" + rest
	}
	return v
}
