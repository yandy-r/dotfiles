package omarchy

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
)

// Menu block markers. Both are whole-line // comments, which Omarchy's
// stripJsonc (shell/plugins/menu/MenuModel.js) removes before parsing, along
// with trailing commas, so the block parses wherever it sits in the object.
const (
	MenuBlockStart = "  // >>> dotf omarchy (managed; do not edit) >>>"
	MenuBlockEnd   = "  // <<< dotf omarchy <<<"
	// menuBlockStartJoined starts a block that SetMenuBlock had to put on a
	// new line of its own (the object continued on the brace's line), so
	// RemoveMenuBlock also takes back the newline it added before it.
	menuBlockStartJoined = "  // >>> dotf omarchy (managed; do not edit; joined) >>>"
)

// MenuScreenshotID is Omarchy's menu row for taking a screenshot.
const MenuScreenshotID = "trigger.capture.screenshot"

// EmptyMenu is the content of a newly created menu extension file.
const EmptyMenu = "{\n}\n"

// Omarchy's stock menu row for MenuScreenshotID, used when the installed
// default menu cannot be read.
const (
	menuScreenshotIcon  = "\uf030"
	menuScreenshotLabel = "Screenshot"
)

// DefaultMenuFile is Omarchy's stock menu definition under omarchyPath.
func DefaultMenuFile(omarchyPath string) string {
	return omarchyPath + "/default/omarchy/omarchy-menu.jsonc"
}

// MenuBlock renders the managed block (markers included, newline-terminated)
// overriding the screenshot menu row's action. Omarchy fills every field a
// user row leaves out with a default ("" for icon, the id for label) before
// merging it over the stock row, so the block repeats the stock row's other
// fields (read from defaultMenu, else the built-in icon and label) to keep the
// row's glyph and label.
func MenuBlock(action, defaultMenu string) string {
	row := defaultScreenshotRow(defaultMenu)
	row["action"] = action
	return MenuBlockStart + "\n" +
		"  " + jsonString(MenuScreenshotID) + ": " + jsonValue(row) + ",\n" +
		MenuBlockEnd + "\n"
}

// defaultScreenshotRow returns the stock screenshot row's fields from the
// JSONC menu file at path, falling back to the built-in icon and label when
// the file or the row cannot be read.
func defaultScreenshotRow(path string) map[string]any {
	fallback := map[string]any{"icon": menuScreenshotIcon, "label": menuScreenshotLabel}
	if path == "" {
		return fallback
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fallback
	}
	items, ok := ParseMenuJSONC(string(data))
	if !ok {
		return fallback
	}
	row, ok := items[MenuScreenshotID]
	if !ok {
		return fallback
	}
	if _, ok := row["label"]; !ok {
		row["label"] = menuScreenshotLabel
	}
	return row
}

var (
	jsoncLineComment   = regexp.MustCompile(`(?m)^[ \t]*//[^\n]*(\n|$)`)
	jsoncTrailingComma = regexp.MustCompile(`,(\s*[}\]])`)
)

// ParseMenuJSONC parses an Omarchy menu file the way Omarchy's MenuModel.js
// readMenuJsonc does (whole-line // comments and trailing commas stripped, an
// optional "items" wrapper) and returns its object rows by id.
func ParseMenuJSONC(raw string) (map[string]map[string]any, bool) {
	stripped := jsoncTrailingComma.ReplaceAllString(jsoncLineComment.ReplaceAllString(raw, ""), "$1")
	var parsed map[string]any
	if err := json.Unmarshal([]byte(stripped), &parsed); err != nil {
		return nil, false
	}
	source := parsed
	if items, ok := parsed["items"].(map[string]any); ok {
		source = items
	}
	out := map[string]map[string]any{}
	for id, v := range source {
		if row, ok := v.(map[string]any); ok {
			out[id] = row
		}
	}
	return out, true
}

// jsonString renders s as a JSON string literal without HTML escaping, so a
// shell command's & and > stay readable.
func jsonString(s string) string { return jsonValue(s) }

// jsonValue renders v as compact JSON without HTML escaping (map keys sorted).
func jsonValue(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // strings and decoded JSON values always encode
	return strings.TrimSuffix(b.String(), "\n")
}

// errNoObject reports menu content without an opening brace.
var errNoObject = errors.New("menu extension file has no top-level { to insert into")

// SetMenuBlock returns content with block in place: replacing an existing
// managed block, or inserted right after the first top-level {. Every other
// byte is preserved, so RemoveMenuBlock gives back the original content.
func SetMenuBlock(content, block string) (string, error) {
	if start, end, joined, ok := findMenuBlock(content); ok {
		if joined {
			block = joinBlock(block)
		}
		return content[:start] + block + content[end:], nil
	}
	brace := firstBrace(content)
	if brace < 0 {
		if strings.TrimSpace(jsoncLineComment.ReplaceAllString(content, "")) != "" {
			return content, errNoObject
		}
		// Empty or comment-only: Omarchy reads that as an empty menu, so give
		// it an object to hold the block.
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		return content + "{\n" + block + "}\n", nil
	}
	if items := itemsBrace(content); items >= 0 {
		// Omarchy reads rows from an "items" object when the file has one
		// (MenuModel.js readMenuJsonc), so the block must go inside it.
		brace = items
	}
	at := brace + 1
	if at < len(content) && content[at] == '\n' {
		return content[:at+1] + block + content[at+1:], nil
	}
	// The object continues on the brace's own line: start the block on a new
	// line, marked joined so its removal also drops that newline, and let the
	// rest of the brace's line follow it.
	return content[:at] + "\n" + joinBlock(block) + content[at:], nil
}

// joinBlock swaps block's start marker for the joined variant.
func joinBlock(block string) string {
	if strings.HasPrefix(block, MenuBlockStart+"\n") {
		return menuBlockStartJoined + block[len(MenuBlockStart):]
	}
	return block
}

// RemoveMenuBlock returns content without the managed block, and whether one
// was present. A joined block also takes the newline SetMenuBlock put before
// it.
func RemoveMenuBlock(content string) (string, bool) {
	start, end, joined, ok := findMenuBlock(content)
	if !ok {
		return content, false
	}
	if joined && start > 0 && content[start-1] == '\n' {
		start--
	}
	return content[:start] + content[end:], true
}

// HasMenuBlock reports whether content holds a managed block, and the block
// text when it does (always with the plain start marker, so it compares equal
// to MenuBlock's output).
func HasMenuBlock(content string) (string, bool) {
	start, end, joined, ok := findMenuBlock(content)
	if !ok {
		return "", false
	}
	block := content[start:end]
	if nl := strings.IndexByte(block, '\n'); joined && nl >= 0 {
		block = MenuBlockStart + block[nl:]
	}
	return block, true
}

// findMenuBlock locates the managed block as whole lines: start is the offset
// of the start-marker line, end the offset just past the end-marker line's
// newline (or the end of content), and joined whether the start marker is the
// joined variant.
func findMenuBlock(content string) (int, int, bool, bool) {
	start, joined := -1, false
	off := 0
	for off <= len(content) {
		nl := strings.IndexByte(content[off:], '\n')
		lineEnd, next := len(content), len(content)+1
		if nl >= 0 {
			lineEnd, next = off+nl, off+nl+1
		}
		line := strings.TrimSpace(content[off:lineEnd])
		switch {
		case start < 0 && line == strings.TrimSpace(MenuBlockStart):
			start = off
		case start < 0 && line == strings.TrimSpace(menuBlockStartJoined):
			start, joined = off, true
		case start >= 0 && line == strings.TrimSpace(MenuBlockEnd):
			return start, min(next, len(content)), joined, true
		}
		if nl < 0 {
			break
		}
		off = next
	}
	return 0, 0, false, false
}

var itemsKey = regexp.MustCompile(`"items"\s*:\s*\{`)

// itemsBrace returns the offset of the { opening the top-level "items"
// object, or -1 when the file has none.
func itemsBrace(content string) int {
	stripped := jsoncTrailingComma.ReplaceAllString(jsoncLineComment.ReplaceAllString(content, ""), "$1")
	var parsed map[string]any
	if json.Unmarshal([]byte(stripped), &parsed) != nil {
		return -1
	}
	if _, ok := parsed["items"].(map[string]any); !ok {
		return -1
	}
	for _, m := range itemsKey.FindAllStringIndex(content, -1) {
		lineStart := strings.LastIndexByte(content[:m[0]], '\n') + 1
		if strings.HasPrefix(strings.TrimSpace(content[lineStart:m[0]]), "//") {
			continue
		}
		return m[1] - 1
	}
	return -1
}

// MenuIDOutsideBlock reports whether content defines id on a non-comment line
// outside the managed block. Such a row would override the block (JSON keys
// resolve last-wins).
func MenuIDOutsideBlock(content, id string) bool {
	rest, _ := RemoveMenuBlock(content)
	key := jsonString(id)
	for _, line := range strings.Split(rest, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "//") {
			continue
		}
		if i := strings.Index(t, key); i >= 0 && strings.HasPrefix(strings.TrimSpace(t[i+len(key):]), ":") {
			return true
		}
	}
	return false
}

// firstBrace returns the offset of the first { outside // line comments and
// string literals, or -1.
func firstBrace(content string) int {
	inString := false
	for i := 0; i < len(content); i++ {
		c := content[i]
		switch {
		case inString:
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == '/' && i+1 < len(content) && content[i+1] == '/':
			nl := strings.IndexByte(content[i:], '\n')
			if nl < 0 {
				return -1
			}
			i += nl
		case c == '{':
			return i
		}
	}
	return -1
}
