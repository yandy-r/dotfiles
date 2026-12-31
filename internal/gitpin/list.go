package gitpin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// URLCheck decides whether a listed repository URL may be cloned. Tests
// substitute a permissive one so they can clone local repositories.
type URLCheck func(string) error

// DecodeList strictly decodes a single JSON document into T, rejecting unknown
// fields and trailing data. kind names the list in errors (for example
// "plugin list" or "theme list").
func DecodeList[T any](data []byte, kind string) (T, error) {
	var zero T
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var l T
	if err := dec.Decode(&l); err != nil {
		return zero, fmt.Errorf("%s: %w", kind, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return zero, fmt.Errorf("%s: trailing data after the document", kind)
	}
	return l, nil
}

// LoadList reads path and passes its bytes to parse. A missing file is not an
// error: it returns exists=false so a first export can create it.
func LoadList[T any](path string, parse func([]byte) (T, error)) (l T, exists bool, err error) {
	var zero T
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return zero, false, nil
	}
	if err != nil {
		return zero, true, fmt.Errorf("read %s: %w", path, err)
	}
	l, err = parse(data)
	if err != nil {
		return zero, true, fmt.Errorf("%s: %w", path, err)
	}
	return l, true, nil
}

// EncodeList renders v as two-space indented JSON with a trailing newline.
// kind names the list in errors (for example "plugin list").
func EncodeList(v any, kind string) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", kind, err)
	}
	return append(data, '\n'), nil
}
