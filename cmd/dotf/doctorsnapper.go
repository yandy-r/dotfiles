package main

import "github.com/yandy-r/dotfiles/internal/snapper"

// checkSnapper warns when `dotf apply --snapper` could not take a snapshot on a
// Linux host with a btrfs root: snapper is missing, or it has no root config
// (ROADMAP R7: apply only warns then, so the rollback point silently does not
// exist). Paths are read under root ("" = the real /). Every other host emits
// no row.
func checkSnapper(s *snapper.Snapshotter, root string) []doctorCheck {
	c := doctorCheck{Category: "snapper", Name: "config", Status: checkOK}
	const create = "`sudo snapper -c root create-config /`"

	health, err := s.Health(root)
	switch {
	case err != nil:
		c.Status = checkWarn
		c.Detail = err.Error()
		c.Remedy = "check permissions on " + snapper.RootConfigPath
	case health == snapper.HealthNotApplicable:
		return nil
	case health == snapper.HealthNotInstalled:
		c.Status = checkWarn
		c.Detail = "snapper is not installed; `dotf apply --snapper` takes no snapshot"
		c.Remedy = "install snapper, then run " + create
	case health == snapper.HealthNoRootConfig:
		c.Status = checkWarn
		c.Detail = "snapper has no root config; `dotf apply --snapper` cannot take a snapshot"
		c.Remedy = "run " + create
	default:
		c.Detail = "snapper is installed and has a root config"
	}
	return []doctorCheck{c}
}
