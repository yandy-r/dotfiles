// Package orca syncs Orca IDE preferences between machines through the
// dotfiles repo (`dotf orca`).
//
// Orca keeps settings in a per-profile SQLite DB (profile-state.db, WAL mode):
// one JSON payload per domain row, each guarded by content_hash =
// sha256(payload) and a revision that must not exceed the profile-wide
// profile_state_meta.revision. This package reads the settings and ui rows
// through a private copy (safe while Orca runs), filters them through a
// governed key table (DefaultDomains), and writes merged payloads back only
// while no Orca process holds the profile, because a running Orca neither
// reloads external changes nor tolerates them (its next save fails with a
// revision conflict). A never-launched profile is seeded through Orca's
// first-launch import file instead. ~/.orca/keybindings.json is copied
// verbatim in both directions.
package orca
