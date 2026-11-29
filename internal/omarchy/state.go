package omarchy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// State is the single source of truth `dotf omarchy` keeps in omarchy.env. The
// file is shell-sourceable so the capture script reads the same values at run
// time.
type State struct {
	ScreenshotTool string // ToolOmarchy or a registered Tool name
	ScreenshotDir  string // absolute
	RecordingDir   string // absolute
}

// DefaultState is Omarchy's own configuration: its tools and directories.
func DefaultState(home string) State {
	return State{
		ScreenshotTool: ToolOmarchy,
		ScreenshotDir:  DefaultScreenshotDir(home),
		RecordingDir:   DefaultRecordingDir(home),
	}
}

// stateHeader opens every state file.
const stateHeader = "# managed by dotf omarchy; edit with `dotf omarchy screenshot use|restore|path`.\n" +
	"# Shell-sourceable: the capture script reads it at every run.\n"

// LoadState reads the state file at path. A missing file is Omarchy's
// defaults with exists=false; a key the file omits keeps its default.
func LoadState(path, home string) (State, bool, error) {
	st := DefaultState(home)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, false, nil
	}
	if err != nil {
		return st, false, fmt.Errorf("read %s: %w", path, err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		if !ok {
			return st, true, fmt.Errorf("%s:%d: expected KEY='value'", path, i+1)
		}
		val, err := shellUnquote(raw)
		if err != nil {
			return st, true, fmt.Errorf("%s:%d: %w", path, i+1, err)
		}
		switch strings.TrimSpace(key) {
		case "SCREENSHOT_TOOL":
			if !validTool(val) {
				return st, true, fmt.Errorf("%s:%d: unknown SCREENSHOT_TOOL %q", path, i+1, val)
			}
			st.ScreenshotTool = val
		case "SCREENSHOT_DIR":
			if val != "" {
				st.ScreenshotDir = val
			}
		case "RECORDING_DIR":
			if val != "" {
				st.RecordingDir = val
			}
		}
	}
	return st, true, nil
}

// Format renders st as the state file's content.
func (st State) Format() string {
	var b strings.Builder
	b.WriteString(stateHeader)
	fmt.Fprintf(&b, "SCREENSHOT_TOOL=%s\n", ShellQuote(st.ScreenshotTool))
	fmt.Fprintf(&b, "SCREENSHOT_DIR=%s\n", ShellQuote(st.ScreenshotDir))
	fmt.Fprintf(&b, "RECORDING_DIR=%s\n", ShellQuote(st.RecordingDir))
	return b.String()
}

// ShellQuote single-quotes s for POSIX sh, closing and reopening the quote
// around each embedded single quote (the quote becomes: close, backslash-quote,
// reopen).
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellUnquote parses one shell word made of single-quoted runs, backslash
// escapes and bare characters (the subset ShellQuote produces, plus bare
// words), stopping at unquoted whitespace or a # comment.
func shellUnquote(raw string) (string, error) {
	var b strings.Builder
	s := strings.TrimLeft(raw, " \t")
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return "", errors.New("unterminated single quote")
			}
			b.WriteString(s[i+1 : i+1+end])
			i += end + 1
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case ' ', '\t':
			rest := strings.TrimSpace(s[i:])
			if rest != "" && !strings.HasPrefix(rest, "#") {
				return "", fmt.Errorf("unexpected %q after value", rest)
			}
			return b.String(), nil
		case '"', '$', '`':
			return "", fmt.Errorf("unsupported %q in value; single-quote it", string(c))
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}
