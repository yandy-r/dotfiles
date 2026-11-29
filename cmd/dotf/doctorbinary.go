package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// doctorSelfExe resolves the running binary; a package var so tests never
// depend on where `go test` built the test binary.
var doctorSelfExe = os.Executable

// checkBinaryPath composes the dotf.path check: warn when the first `dotf` on
// PATH is not the binary running doctor. That is the "I installed a new dotf
// but the shell still runs the old one" trap: a stale copy in an earlier PATH
// dir (e.g. a version manager's Go bin dir ahead of $GOBIN) silently shadows a
// fresh `go install`, and the shell's completions are generated from it too.
//
// No row is emitted when doctor itself runs from a `go run`/`go test` build
// dir or when dotf is not on PATH at all: neither says anything about which
// binary a shell runs.
func checkBinaryPath(pathEnv string) []doctorCheck {
	self, err := doctorSelfExe()
	if err != nil || strings.Contains(filepath.ToSlash(self), "/go-build") {
		return nil
	}
	selfInfo, err := os.Stat(self)
	if err != nil {
		return nil
	}
	hits := dotfOnPath(pathEnv)
	if len(hits) == 0 {
		return nil
	}
	first := hits[0]
	if firstInfo, err := os.Stat(first); err == nil && os.SameFile(selfInfo, firstInfo) {
		return []doctorCheck{{
			Category: "dotf", Name: "path", Status: checkOK,
			Detail: "the first dotf on PATH is this binary (" + first + ")",
		}}
	}
	items := make([]doctorItem, 0, len(hits))
	for i, h := range hits {
		action := "shadowed"
		if i == 0 {
			action = "runs"
		}
		items = append(items, doctorItem{Kind: "binary", Name: h, Dest: h, Action: action})
	}
	return []doctorCheck{{
		Category: "dotf", Name: "path", Status: checkWarn,
		Detail: fmt.Sprintf("`dotf` on PATH runs %s, not this binary (%s)", first, self),
		Remedy: "remove the stale copy at " + first + " (or put this binary's dir earlier on PATH), then `hash -r` and regenerate completions with `dotf completion --install --force`",
		Items:  items,
	}}
}

// dotfOnPath lists every executable named dotf on pathEnv, in PATH order, each
// directory once.
func dotfOnPath(pathEnv string) []string {
	var hits []string
	seen := make(map[string]bool)
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		p := filepath.Join(dir, progName)
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() || fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		hits = append(hits, p)
	}
	return hits
}
