package main

import (
	"fmt"
	"strings"

	"github.com/yandy-r/dotfiles/internal/orca"
)

// checkOrca reports orca.drift (apply would change the live profile) and
// orca.unmanaged (live keys the governed table does not classify yet). Both
// only ever warn: an unsynced editor is not a broken host. They are omitted
// entirely when the repo has no Orca export and the host has no Orca profile,
// so hosts that do not use Orca see nothing. The read goes through a private
// DB copy, so it is safe while Orca runs.
func checkOrca(eng *orca.Engine, engErr error) []doctorCheck {
	if engErr != nil {
		return nil
	}
	exported := dirExists(eng.Paths.RepoDir)
	if !exported && !eng.Paths.HasDB() {
		return nil
	}
	rep, err := eng.Diff()
	if err != nil {
		return []doctorCheck{{
			Category: "orca", Name: "drift", Status: checkWarn,
			Detail: "orca diff failed: " + err.Error(),
			Remedy: "run `dotf orca diff` to see the error",
		}}
	}

	drift := doctorCheck{Category: "orca", Name: "drift", Status: checkOK, Detail: "live profile matches orca/files/"}
	switch {
	case !exported:
		drift.Status, drift.Detail, drift.Remedy = checkWarn, "orca/files/ does not exist", "run `dotf orca export`"
	case rep.Drifted():
		var parts []string
		for _, d := range rep.Domains {
			if n := len(d.Changed) + len(d.RepoOnly); n > 0 {
				parts = append(parts, fmt.Sprintf("%s=%d", d.Domain, n))
			}
		}
		if rep.Keybindings.Drifted() {
			parts = append(parts, "keybindings")
		}
		drift.Status = checkWarn
		drift.Detail = "apply would change: " + strings.Join(parts, ", ")
		drift.Remedy = "review `dotf orca diff`, then `dotf orca apply` (Orca quit) or `dotf orca export`"
	}

	unmanaged := doctorCheck{Category: "orca", Name: "unmanaged", Status: checkOK, Detail: "every live key is classified"}
	if rep.Fresh {
		unmanaged.Detail = "no live profile yet"
	} else if n := rep.Unmanaged(); n > 0 {
		var keys []string
		for _, d := range rep.Domains {
			for _, k := range d.Unmanaged {
				keys = append(keys, d.Domain+"."+k)
			}
		}
		unmanaged.Status = checkWarn
		unmanaged.Detail = fmt.Sprintf("%d live key(s) not in the governed table: %s", n, strings.Join(keys, ", "))
		unmanaged.Remedy = "classify them in internal/orca/table.go (unmanaged keys are never synced)"
	}
	return []doctorCheck{drift, unmanaged}
}
