package t3config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Entry is one portable value: a path and the whole JSON value at it.
type Entry struct {
	Path  []string
	Value any
}

// Name is the display form of a path: segments joined with ".", with the
// bytes that delimit it or a key=value line percent-encoded inside a segment.
func Name(path []string) string {
	parts := make([]string, len(path))
	for i, s := range path {
		var b strings.Builder
		for _, c := range []byte(s) {
			if c < 0x20 || c == 0x7f || strings.IndexByte("%.,=:", c) >= 0 {
				fmt.Fprintf(&b, "%%%02X", c)
			} else {
				b.WriteByte(c)
			}
		}
		parts[i] = b.String()
	}
	return strings.Join(parts, ".")
}

// Decode parses one settings document. Numbers keep their exact spelling, and
// anything but a single JSON object is an error: writing over a document dotf
// cannot fully read would destroy settings.
func Decode(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the JSON document")
	}
	doc, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("not a JSON object")
	}
	return doc, nil
}

// Encode renders doc with sorted keys, two-space indent and a final newline.
func Encode(doc map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Extraction is a document split by the table.
type Extraction struct {
	// Portable entries, sorted by Name.
	Portable []Entry
	// Unmanaged are the names no rule covers, sorted.
	Unmanaged []string
	// Rejected are portable paths that failed a content guard, or whose map
	// entry lacks a required child, sorted.
	Rejected []string

	// guarded are the paths behind Rejected whose value failed a guard.
	guarded [][]string
}

// Extract splits doc into what may travel and what may not. It is the only
// filter: export, diff and apply all read both sides through it, so a
// hand-edited repo file cannot write a path or value export would refuse.
func Extract(spec FileSpec, doc map[string]any) Extraction {
	var out Extraction
	walk(spec, nil, doc, &out)
	// Filtered against a copy: DeleteFunc shifts the slice it is walking.
	all := slices.Clone(out.Portable)
	out.Portable = slices.DeleteFunc(out.Portable, func(e Entry) bool {
		if spec.complete(e.Path, all) {
			return false
		}
		out.Rejected = append(out.Rejected, Name(e.Path))
		return true
	})
	slices.Sort(out.Unmanaged)
	slices.Sort(out.Rejected)
	return out
}

func walk(spec FileSpec, prefix []string, node map[string]any, out *Extraction) {
	for _, key := range slices.Sorted(maps.Keys(node)) {
		path := append(slices.Clone(prefix), key)
		value := node[key]
		class, inner := spec.classify(path)
		switch {
		case class.travels():
			if safeKeys(path) && safeValue(value) && fits(class, value) {
				out.Portable = append(out.Portable, Entry{Path: path, Value: value})
			} else {
				out.Rejected = append(out.Rejected, Name(hideUnsafe(path)))
				out.guarded = append(out.guarded, path)
			}
		case class != ClassUnmanaged:
			// Local or sensitive: stays here, by design.
		case inner:
			if child, ok := value.(map[string]any); ok {
				walk(spec, path, child, out)
				continue
			}
			out.Unmanaged = append(out.Unmanaged, Name(hideUnsafe(path)))
		default:
			out.Unmanaged = append(out.Unmanaged, Name(hideUnsafe(path)))
		}
	}
}

// classify returns path's class, and whether path is a strict prefix of a rule
// (so the walk must descend).
func (f FileSpec) classify(path []string) (Class, bool) {
	inner := false
	for _, r := range f.Rules {
		if len(r.Path) < len(path) || !matches(r.Path[:len(path)], path) {
			continue
		}
		if len(r.Path) == len(path) {
			return r.Class, false
		}
		inner = true
	}
	return ClassUnmanaged, inner
}

func matches(pattern, path []string) bool {
	for i, seg := range pattern {
		if seg != "*" && seg != path[i] {
			return false
		}
	}
	return true
}

// complete reports whether the map entry path belongs to has all its required
// children among entries.
func (f FileSpec) complete(path []string, entries []Entry) bool {
	need, ok := f.Required[path[0]]
	if !ok || len(path) < 2 {
		return true
	}
	for _, child := range need {
		want := []string{path[0], path[1], child}
		if !slices.ContainsFunc(entries, func(e Entry) bool { return slices.Equal(e.Path, want) }) {
			return false
		}
	}
	return true
}

var (
	uuidRE = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	// secretKeyRE names keys that hold credentials wherever they appear. It
	// backs the table up inside values the table carries whole.
	secretKeyRE = regexp.MustCompile(`(?i)(api[-_]?key|secret|password|passwd|token$|access[-_]?token|credential|managementkey|redacted|^sensitive$|^authorization$)`)
	// tokenRE matches well-known credential shapes inside any string.
	tokenRE = regexp.MustCompile(`\b(sk[-_][A-Za-z0-9_-]{16,}|glpat-[A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{20,}|hf_[A-Za-z0-9]{20,}|xai-[A-Za-z0-9]{20,}|gsk_[A-Za-z0-9]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[abpr]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})`)
	// urlUserRE matches a URL carrying userinfo.
	urlUserRE = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^/\s@]+@`)
	// homeRE matches an absolute path into a home directory, which names the
	// local user.
	homeRE = regexp.MustCompile(`(^|[^A-Za-z0-9_~.-])(/var)?(/mnt/[a-z])?(/home/|/Users/|/root/)|[A-Za-z]:[\\/]+Users[\\/]`)
)

func safeKeys(path []string) bool {
	return !slices.ContainsFunc(path, func(s string) bool { return !safeString(s) })
}

// safeValue reports whether v is free of redaction placeholders, credential
// keys and shapes, device or account UUIDs, and home directory paths. An unsafe
// part rejects the whole value: exporting half a value would change it.
func safeValue(v any) bool {
	switch t := v.(type) {
	case string:
		return safeString(t)
	case []any:
		return !slices.ContainsFunc(t, func(e any) bool { return !safeValue(e) })
	case map[string]any:
		for k, e := range t {
			if secretKeyRE.MatchString(k) || !safeKeys([]string{k}) || !safeValue(e) {
				return false
			}
		}
	}
	return true
}

// hideUnsafe masks the segments that are themselves unsafe to print.
func hideUnsafe(path []string) []string {
	out := slices.Clone(path)
	for i, s := range out {
		if !safeString(s) {
			out[i] = "(hidden)"
		}
	}
	return out
}

func safeString(s string) bool {
	return !strings.ContainsRune(s, '•') && !uuidRE.MatchString(s) &&
		!tokenRE.MatchString(s) && !urlUserRE.MatchString(s) && !homeRE.MatchString(s)
}

// travels reports whether values of the class may leave the machine at all.
func (c Class) travels() bool {
	switch c {
	case ClassPortable, ClassHomePath, ClassURL, ClassSearchEngine:
		return true
	default:
		return false
	}
}

// fits applies the class's own condition on top of the guards.
func fits(class Class, v any) bool {
	s, ok := v.(string)
	switch class {
	case ClassHomePath:
		return ok && (s == "~" || strings.HasPrefix(s, "~/"))
	case ClassSearchEngine:
		return ok && s != "custom"
	case ClassURL:
		return ok && publicURL(s)
	default:
		return true
	}
}

func publicURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".lan", ".home", ".corp", ".home.arpa", ".ts.net"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

// Build renders entries as a nested document.
func Build(entries []Entry) (map[string]any, error) {
	doc := map[string]any{}
	for _, e := range entries {
		if err := set(doc, e); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

// Merge writes source's entries into live in place. Every other live value is
// left as it was; nothing is ever deleted.
func Merge(spec FileSpec, live map[string]any, source []Entry) ([]Change, error) {
	changes := Compare(spec, source, live)
	for _, c := range changes {
		if err := set(live, Entry{Path: c.Path, Value: c.Want}); err != nil {
			return nil, err
		}
	}
	return changes, nil
}

// set never replaces a non-object on the way down: that means the document has
// a shape the table does not know, and guessing would lose it.
func set(doc map[string]any, e Entry) error {
	node := doc
	for i, seg := range e.Path[:len(e.Path)-1] {
		child, present := node[seg]
		if !present || child == nil {
			child = map[string]any{}
			node[seg] = child
		}
		m, ok := child.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is not an object", Name(e.Path[:i+1]))
		}
		node = m
	}
	node[e.Path[len(e.Path)-1]] = e.Value
	return nil
}

func lookup(doc map[string]any, path []string) (any, bool) {
	var cur any = doc
	for _, seg := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[seg]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// Change is one value apply writes. Present is false when the live side lacks
// the path.
type Change struct {
	Path    []string
	Have    any
	Want    any
	Present bool
}

// Compare lists the entries whose live value differs, in source order. A live
// value that fails the guards is this machine's own (an absolute homePath, a
// private URL) and is never replaced.
func Compare(spec FileSpec, source []Entry, live map[string]any) []Change {
	guarded := Extract(spec, live).guarded
	var out []Change
	for _, e := range source {
		if slices.ContainsFunc(guarded, func(p []string) bool { return slices.Equal(p, e.Path) }) {
			continue
		}
		have, ok := lookup(live, e.Path)
		if ok && reflect.DeepEqual(have, e.Value) {
			continue
		}
		out = append(out, Change{Path: e.Path, Have: have, Want: e.Value, Present: ok})
	}
	return out
}
