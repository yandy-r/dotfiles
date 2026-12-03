package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/yandy-r/dotfiles/internal/backend"
	"github.com/yandy-r/dotfiles/internal/manifest"
	"github.com/yandy-r/dotfiles/internal/platform"
)

// checkSystemMise emits packages.system-mise: a warning for every applicable
// package that a system-wide mise config (Omarchy's /etc/mise/conf.d) now
// provides while a dotf-installed copy is still on disk. That leftover copy
// duplicates the system one and can shadow it on PATH; `dotf install --remove`
// removes only dotf's copy. No such package on the host yields no check at
// all, so non-Omarchy hosts see no new row.
func checkSystemMise(m *manifest.Manifest, engine *backend.Engine, info platform.Info) []doctorCheck {
	var provided int
	var items []doctorItem
	var names []string
	for _, pkg := range m.Packages {
		if _, ok := backend.SystemMiseProvider(pkg); !ok {
			continue
		}
		if ok, err := engine.Applicable(pkg, info); err != nil || !ok {
			continue
		}
		provided++
		leftovers := backend.SystemMiseLeftovers(pkg)
		for _, p := range leftovers {
			items = append(items, doctorItem{Kind: "system-mise", Name: pkg.Name, Action: "duplicate", Dest: p})
		}
		if len(leftovers) > 0 {
			names = append(names, pkg.Name)
		}
	}
	if provided == 0 {
		return nil
	}
	if len(items) == 0 {
		return []doctorCheck{{
			Category: "packages", Name: "system-mise", Status: checkOK,
			Detail: fmt.Sprintf("%d packages provided by the system mise config; no leftover dotf copies", provided),
		}}
	}
	sort.Strings(names)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].Dest < items[j].Dest
	})
	return []doctorCheck{{
		Category: "packages", Name: "system-mise", Status: checkWarn,
		Detail: fmt.Sprintf("%d of %d system-mise-provided packages still have a dotf-installed copy", len(names), provided),
		Remedy: "remove the duplicate dotf copies (the system mise copy stays): dotf install --remove " + strings.Join(names, " "),
		Items:  items,
	}}
}
