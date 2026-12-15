package sysconfig

import (
	"slices"
	"strings"
)

// hostsLoopbackName is the Debian-convention loopback IP that carries the
// static hostname in /etc/hosts (distinct from 127.0.0.1 localhost).
const hostsLoopbackName = "127.0.1.1"

// hostsLineNames returns the host names of an /etc/hosts line whose address is
// 127.0.1.1, stopping at a "#" comment, and whether the line is such a line.
func hostsLineNames(line string) ([]string, bool) {
	if i := strings.IndexByte(line, '#'); i >= 0 {
		line = line[:i]
	}
	fields := strings.Fields(line)
	if len(fields) == 0 || fields[0] != hostsLoopbackName {
		return nil, false
	}
	return fields[1:], true
}

// hostsNeedsUpdate reports whether no 127.0.1.1 line lists name among its host
// names — i.e. whether renderHosts would change anything. The name may be any
// of the line's names: the Debian installer writes the FQDN first and the
// short name as an alias ("127.0.1.1 web01.example.lan web01").
func hostsNeedsUpdate(content []byte, name string) bool {
	for _, line := range strings.Split(string(content), "\n") {
		if names, ok := hostsLineNames(line); ok && slices.Contains(names, name) {
			return false
		}
	}
	return true
}

// hostsDomain returns the domain of the host's FQDN among names: the part after
// the first label of a dotted name whose first label is name or one of the
// line's dotless names. An unrelated dotted alias yields "".
func hostsDomain(names []string, name string) string {
	for _, n := range names {
		label, domain, ok := strings.Cut(n, ".")
		if !ok || label == "" || domain == "" {
			continue
		}
		if label == name || slices.Contains(names, label) {
			return domain
		}
	}
	return ""
}

// renderHosts returns content with a canonical 127.0.1.1 line for name
// ensured. An existing 127.0.1.1 line is replaced in place (not duplicated);
// when it carries the host's FQDN the domain is kept, so the line becomes
// "127.0.1.1 <name>.<domain> <name>" and `hostname -f` keeps resolving. All
// other lines — including "127.0.0.1 localhost" — are preserved. The trailing
// newline layout of content is preserved.
func renderHosts(content []byte, name string) []byte {
	desired := func(names []string) string {
		if !strings.Contains(name, ".") {
			if domain := hostsDomain(names, name); domain != "" {
				return hostsLoopbackName + "\t" + name + "." + domain + " " + name
			}
		}
		return hostsLoopbackName + "\t" + name
	}

	lines := strings.Split(string(content), "\n")
	out := make([]string, 0, len(lines)+1)
	replaced := false

	for _, line := range lines {
		if names, ok := hostsLineNames(line); ok {
			if !replaced {
				out = append(out, desired(names))
				replaced = true
			}
			// Drop any further duplicate 127.0.1.1 lines.
			continue
		}
		out = append(out, line)
	}

	if !replaced {
		if n := len(out); n > 0 && out[n-1] == "" {
			// Insert before the trailing empty element so a trailing newline
			// is preserved.
			out = append(out[:n-1], desired(nil), "")
		} else {
			out = append(out, desired(nil))
		}
	}

	return []byte(strings.Join(out, "\n"))
}
