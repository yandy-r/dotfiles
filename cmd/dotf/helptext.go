package main

import "flag"

// This file is the PROSE single source of truth for `dotf` help: the
// commandHelp type, the ordered helpRegistry, and the header/conventions/
// environment string consts. It holds DATA only — no rendering logic (that
// lives in help.go) — so both files stay well under the ~500-line soft cap as
// the per-command descriptions grow.

// commandHelp is one command's documentation. Flag descriptions are NOT stored
// here: setFlags registers the command's real flags on a flagset so the help
// renderer reads their usage strings verbatim (DRY). setFlags is nil for
// commands with no flags (version, help).
type commandHelp struct {
	name     string
	summary  string
	usage    string
	long     string
	examples []string
	setFlags func(*flag.FlagSet)
}

const tagline = "dotfiles provisioning CLI"

// conventions is the stdout/stderr contract and exit-code legend, shown in
// global help.
const conventions = "Conventions:\n" +
	"  stdout carries machine-greppable key=value data (JSON with --json); stderr carries diagnostics.\n" +
	"  Flags: shown with double dashes (--name); a single dash (-name) is equivalent.\n" +
	"  Exit codes: 0 success; 1 completed-with-failures or soft error;\n" +
	"              2 usage error (bad flag); 3 hard abort (apply preconditions)."

// envHelp lists the environment variables that influence the CLI, shown
// (indented) under the global-help Environment section.
const envHelp = "DOTF_MANIFEST   default manifest path (--manifest overrides)\n" +
	"DOTF_NO_USER_CONFIG  disable the ~/.config/dotf user-config overlay (--no-user-config)\n" +
	"DOTFILES_ROOT   dotfiles repo root for source resolution\n" +
	"ACCESSIBLE      set to force plan/apply into accessible (non-TUI) mode\n" +
	"apply env twins NON_INTERACTIVE, FORCE_INSTALL, ENABLE_GAMING,\n" +
	"                HYPRLAND, SNAPPER, PLASMA, T3 (each =true mirrors its flag)\n" +
	"T3CODE_HOME     T3 Code home for dotf t3 (--base-dir overrides; default ~/.t3)"

// helpRegistry is the ordered command catalog: display order in global help,
// documentation order here, and the drift guard's expected set. Every
// dispatchable command in main.go's switch MUST have an entry here (enforced by
// TestHelpRegistry_CoversDispatch); "help" is listed too but is handled before
// the switch.
var helpRegistry = []commandHelp{
	{
		name:    "version",
		summary: "Print the dotf version and build commit",
		usage:   "dotf version",
		long: "Print the dotf CLI version and the git commit it was built from, as a single\n" +
			"line to stdout. Reads nothing about the host. The global --version and -v\n" +
			"flags are equivalent.",
		examples: []string{"dotf version", "dotf --version"},
	},
	{
		name:    "platform",
		summary: "Print detected platform facts (os, arch, package manager, distro)",
		usage:   "dotf platform [--env | --json] [--write]",
		long: "Print the detected host platform as machine-greppable key=value pairs:\n" +
			"operating system, CPU architecture, package manager, container status, Linux\n" +
			"distro and release, the Debian/Ubuntu base, and whether a desktop session or\n" +
			"Omarchy was found. Without flags it reads only and changes nothing.\n\n" +
			"--json prints the same fields as a document; it cannot be combined with --env.\n" +
			"--env prints the platform as shell export lines instead (schema, host, os,\n" +
			"arch, container, package manager, distro, codename, Homebrew prefix).\n" +
			"--write atomically writes those lines to the platform env cache, which\n" +
			"common/platform.sh loads at shell startup instead of re-detecting; it prints\n" +
			"nothing on success. apply and link refresh the cache after a successful run.",
		examples: []string{
			"dotf platform",
			"dotf platform --json",
			"dotf platform --env",
			"dotf platform --write",
		},
		setFlags: func(fs *flag.FlagSet) { setPlatformFlags(fs) },
	},
	{
		name:    "plan",
		summary: "Preview the resolved package selection; applies nothing",
		usage:   "dotf plan [flags]",
		long: "Resolve the provisioning manifest, detect the host platform, and drive the\n" +
			"interactive selection wizard, then print the resolved package selection as\n" +
			"key=value lines to stdout. Applies nothing to the host - use apply to\n" +
			"provision. Falls back to accessible (non-TUI) mode when stdout is not a\n" +
			"terminal or ACCESSIBLE is set.",
		examples: []string{
			"dotf plan",
			"dotf plan --manifest ./manifest/packages.toml",
			"dotf plan --json",
		},
		setFlags: func(fs *flag.FlagSet) { setReadFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "install",
		summary: "Install packages declared in the manifest",
		usage:   "dotf install [flags] [name...]",
		long: "Resolve the manifest, detect the host platform, and install the declared\n" +
			"packages via the backend engine. Selection:\n" +
			"  - With no --intent the default set is installed: the automatic members\n" +
			"    of the default intents (base, dev), the same packages as bare\n" +
			"    apply --headless.\n" +
			"  - Each --intent selects that intent's automatic members instead of the\n" +
			"    default set (repeatable).\n" +
			"  - An intent's optional members are never installed on their own: --with\n" +
			"    <name> adds one package (and its platform siblings), and --all adds\n" +
			"    every optional member of the selected intents. --all with no --intent\n" +
			"    selects every manifest package, opt-in intents included.\n" +
			"  - --only <name> and positional names (folded into the --only set)\n" +
			"    install exactly those packages, independent of --intent; --with cannot\n" +
			"    be combined with them. --skip excludes names last.\n" +
			"dotf status, diff and plan --json mark optional packages.\n\n" +
			"Packages whose backend cannot run on this host are skipped as\n" +
			"\"not-applicable\", not failed. GUI packages (claude-desktop, espanso) are also\n" +
			"not-applicable without a graphical session (SSH, TTY, container), even with\n" +
			"--only. A name selects its exact <name>-arch/-debian/-linux/-macos/-fedora/\n" +
			"-arm64 siblings too, so\n" +
			"claude-desktop picks the apt package on Debian/Ubuntu, the Homebrew cask on\n" +
			"macOS, and a local RPM repacked from the verified official .deb on Fedora.\n" +
			"Failures are collected non-fatally and the run\n" +
			"exits 1 if any package failed.\n" +
			"\n" +
			"--update updates named package(s) in place, --remove removes them, and\n" +
			"--adopt verifies pre-receipt (unknown) installs against their manifest/lock\n" +
			"pin and records receipts without replacing binaries; all three are mutually\n" +
			"exclusive and dispatch only to backends that declare support (custom-script\n" +
			"packages must list the action in their manifest actions). An update or adopt\n" +
			"the backend cannot perform is skipped as \"unsupported\" with its reason; a\n" +
			"remove fails that package (exit 1). --update and --remove require an explicit\n" +
			"target (a name, --only, or --intent) — they never operate on the implicit\n" +
			"whole-manifest set. Bare --adopt checks every adoptable package in the\n" +
			"manifest without sudo, or narrows to --intent/--only/names; matching unknown\n" +
			"installs become \"adopted\" (now state=current) without touching installed\n" +
			"files, and non-matching ones are skipped as \"mismatch\" untouched.\n" +
			"--update skips a package that is not installed, a pinned package (or a\n" +
			"downloaded font, or a toolchain package with a tag) whose install\n" +
			"receipt already matches its pin\n" +
			"(\"up-to-date\"), and one found outside dotf's install location\n" +
			"(\"foreign\"); --force overrides the last two. --force also passes --force to\n" +
			"uv, pipx and mise, so they reinstall a version they already have. When --update (without --force)\n" +
			"runs on an unknown pinned install whose on-disk version already matches the\n" +
			"pin, it records the receipt without replacing the binary (\"adopted\").\n" +
			"Rolling installers and git clones are always re-fetched. --remove skips a\n" +
			"package already absent. --json prints one report document instead of the\n" +
			"result lines.",
		examples: []string{
			"dotf install",
			"dotf install --dry-run",
			"dotf install --all --dry-run",
			"dotf install --dry-run --json",
			"dotf install --intent ai --intent desktop",
			"dotf install --intent desktop --all",
			"dotf install --with obsidian",
			"dotf install claude",
			"dotf install --only claude-desktop --only espanso",
			"dotf install --adopt",
			"dotf install --adopt --dry-run",
			"dotf install claude --update",
			"dotf install claude --remove",
		},
		setFlags: func(fs *flag.FlagSet) { setInstallFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "status",
		summary: "Report installed state for every declared package",
		usage:   "dotf status [flags]",
		long: "Resolve the manifest and probe installed state for every declared package\n" +
			"(read-only), printing one sorted \"package=NAME backend=BACKEND\n" +
			"installed=BOOL\" line per package to stdout. Packages whose backend cannot\n" +
			"run on this host (e.g. repo on a non-apt host) are not probed and are\n" +
			"printed with \"applicable=false\" instead of installed state. Packages with an\n" +
			"install receipt (github-release, script-url, git-clone, font, and\n" +
			"go/uv/mise toolchain packages with a tag) also print\n" +
			"\"state=current|outdated|unknown|foreign\" from comparing the receipt with the\n" +
			"manifest/lock pin. The comparison is offline; --online also downloads the\n" +
			"checksums_asset sidecar of packages whose checksum is not known locally.\n" +
			"A package whose probe fails prints \"state=error\" instead of\n" +
			"installed state, with the reason on stderr; the others are still reported and\n" +
			"the exit code is 1. --counts appends\n" +
			"an aggregate backend/class histogram (count.* lines, or a summary object with\n" +
			"--json) for governance visibility.",
		examples: []string{
			"dotf status",
			"dotf status --manifest ./manifest/packages.toml",
			"dotf status --json",
			"dotf status --counts",
		},
		setFlags: func(fs *flag.FlagSet) { setDriftFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "diff",
		summary: "Report missing or outdated package drift (exit 1 on drift)",
		usage:   "dotf diff [flags]",
		long: "Resolve the manifest and probe installed state (read-only), printing only\n" +
			"declared-but-not-installed drift as \"drift=declared-not-installed\" lines and\n" +
			"receipt-backed packages whose installed version, release asset or checksum\n" +
			"differs from the pin as\n" +
			"\"drift=declared-outdated ... have=VERSION want=VERSION\" lines to stdout\n" +
			"(fix with dotf install --update). --online also downloads the checksums_asset\n" +
			"sidecar of packages whose checksum is not known locally, which catches a\n" +
			"release re-published at the same tag; --update treats such a package as up to\n" +
			"date, so check the release, then add --force. Packages whose backend cannot run on\n" +
			"this host are not applicable and never count as drift. A package whose probe\n" +
			"fails prints a \"drift=probe-error\" line, with the reason on stderr. Exits 1\n" +
			"when any drift is present or any probe failed, so it doubles\n" +
			"as a CI convergence check. --counts appends an aggregate backend/class\n" +
			"histogram over the drift set (count.* lines, or a summary object with --json).",
		examples: []string{
			"dotf diff",
			"dotf diff --manifest ./manifest/packages.toml",
			"dotf diff --json",
			"dotf diff --counts",
			"dotf diff --online",
		},
		setFlags: func(fs *flag.FlagSet) { setDriftFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "doctor",
		summary: "Diagnose host health: platform, prerequisites, packages, lock, symlinks, sysconfig",
		usage:   "dotf doctor [flags]",
		long: "Run read-only health checks over the host and print one\n" +
			"\"check.CATEGORY.NAME=ok|warn|fail\" line per check to stdout, followed by a\n" +
			"\"doctor.total/ok/warn/fail\" summary line. stdout is status-only and stable\n" +
			"(greppable check.*=status lines only); all human detail goes to stderr. Every\n" +
			"non-ok check prints an aggregate remedy line on stderr, and — for\n" +
			"packages.drift, lock.coverage, symlinks.pending, symlinks.stale and\n" +
			"plasma.drift — one\n" +
			"indented \"  - item\" line per missing package (name, backend, class), pending\n" +
			"link (action + dest), stale link (reason + dest) or drifted plasma file\n" +
			"(action + dest). A failed package probe fails packages.drift and gets its own\n" +
			"item line; the other packages are still checked. With\n" +
			"--verbose, ok checks also print their evidence on stderr (the platform tuple,\n" +
			"prerequisite paths found, the full applicable-package tally, symlink health,\n" +
			"and sysconfig support level). Checks cover platform compatibility, required\n" +
			"prerequisites (git, a download tool, the package manager, sudo),\n" +
			"declared-package drift (via the same truthful probe as status/diff; it warns\n" +
			"only about the default set bare `dotf install` selects, with its requires,\n" +
			"and gives other missing packages as a count), symlink\n" +
			"health (broken, not-yet-created, and stale links into the repo — the latter\n" +
			"warn with a dotf link --prune remedy), the symlink backup dirs (count and\n" +
			"size; warns above 10 with a dotf backup prune remedy), sysconfig support for\n" +
			"this OS plus one sysconfig.FIELD row per field the manifest's [sysconfig]\n" +
			"table manages (warns when the host differs; doctor never runs sudo, so\n" +
			"firewall rules only root can read are reported as not fully checked, with\n" +
			"--verbose), dotf.lock (lock.parse fails when it does not load; lock.coverage\n" +
			"warns when a pinned package is stale in it or missing for this platform; use\n" +
			"dotf lock --check for the full online check), snapper.config (Linux with a\n" +
			"btrfs root only; warns when snapper or its root config is missing, so dotf\n" +
			"apply --snapper would take no snapshot), whether pacman's [multilib] repo is enabled (Arch x86_64 only; warns\n" +
			"on a desktop host, since steam and the lib32-* gaming packages need it), and KDE\n" +
			"Plasma drift plus whether plasma/files/ has been exported\n" +
			"(both omitted on an OS plasma does not target or without plasmashell), and on an Omarchy\n" +
			"host omarchy.capture: drift from the `dotf omarchy screenshot` state (warn only),\n" +
			"and, with a plugin list, omarchy.plugins: installed plugins that differ from\n" +
			"omarchy/plugins.json (warn only; read-only and offline, it never fetches),\n" +
			"and, with a theme list, omarchy.themes: installed themes or the theme in use\n" +
			"differing from omarchy/themes.json (warn only; read-only and offline).\n" +
			"t3.drift and t3.version warn when T3 Code settings differ from t3/files/, or the\n" +
			"installed T3 version differs from the exported one in major or minor (omitted\n" +
			"when T3 Code is not installed or nothing is exported).\n" +
			"With an Orca export or profile present, orca.drift and orca.unmanaged (warn only).\n" +
			"dotf.path warns when the first `dotf` on PATH is not the running binary (a\n" +
			"stale copy shadowing a fresh install, whose completions go stale with it).\n" +
			"Applies nothing. The symlink checks use the built-in link table, so\n" +
			"--manifest affects only the package/lock/sysconfig checks. Exits 1 when any check\n" +
			"fails; warnings (e.g. an un-provisioned host) stay green. --json emits the\n" +
			"full report — including the additive per-check items array — to stdout; the\n" +
			"default --json shape is unchanged for checks that carry no items.",
		examples: []string{
			"dotf doctor",
			"dotf doctor --verbose",
			"dotf doctor --json",
			"dotf doctor --manifest ./manifest/packages.toml",
		},
		setFlags: func(fs *flag.FlagSet) { setDoctorFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "link",
		summary: "Provision the dotfiles symlink set into $HOME",
		usage:   "dotf link [flags]",
		long: "Link the static dotfiles table (bash, zsh, shared configs, and application\n" +
			"directories) into $HOME using the engine's plan/apply/validate split.\n" +
			"Symlinks live under $HOME, so the operation is unprivileged. The link set is\n" +
			"the built-in default table, so there is deliberately no --manifest flag.\n" +
			"Every real file or directory a link replaces is first copied into\n" +
			"~/.config/dotfiles_backup_<epoch> (named on stderr when used) together with a\n" +
			".dotf-backup.json manifest; recover with dotf backup restore <id> (see dotf\n" +
			"backup list). --no-backup opts out, and --backup is accepted as the explicit\n" +
			"spelling of the default (--backup=false does NOT disable backups; use\n" +
			"--no-backup).\n" +
			"stdout groups destinations per operation: link.create= (nothing there),\n" +
			"link.repoint= (a symlink retargeted), link.replace= (a real file replaced),\n" +
			"plus link.backup=, link.remove=, link.copy= and link.skip=.\n" +
			"After applying, links are validated; a real file where a symlink was expected,\n" +
			"or a dangling link whose source exists, exits 1. --prune first removes stale\n" +
			"symlinks into the repo, found in the parent dirs of the table's dests: a\n" +
			"non-table link whose target in the repo is missing, or that still points at\n" +
			"a managed source from an old location; and a table link whose source was\n" +
			"deleted. Parent-dir links (e.g. ~/.config/zed -> repo zed), links under\n" +
			"plasma/files/ (left to dotf plasma), links to the repo root and live links\n" +
			"to other repo paths (e.g. ~/.claude) are never pruned, nor are real files.\n" +
			"With --dry-run the prune candidates are listed as link.prune= and nothing is\n" +
			"removed. To remove managed links on purpose, use dotf unlink. The opt-in\n" +
			"desktop set is the Hyprland/wlroots stack and is not what a KDE/Plasma host\n" +
			"wants\n" +
			"(that is dotf plasma). --json prints one report document instead of the\n" +
			"link.* lines.",
		examples: []string{
			"dotf link --dry-run",
			"dotf link",
			"dotf link --no-backup",
			"dotf link --dry-run --hyprland",
			"dotf link --dry-run --json",
			"dotf link --prune --dry-run",
			"dotf link --prune",
		},
		setFlags: func(fs *flag.FlagSet) { setLinkFlags(fs) },
	},
	{
		name:    "unlink",
		summary: "Remove managed symlinks, optionally restoring backups",
		usage:   "dotf unlink <dest...|--all> [flags]",
		long: "Remove the named managed symlinks from $HOME. Dests are $HOME-relative link\n" +
			"table names (a leading ~/ is accepted); --all targets every table entry\n" +
			"across all facets. Unknown names fail before anything changes; giving no\n" +
			"dest and no --all, or dests together with --all, is a usage error.\n" +
			"\n" +
			"Only a symlink that points into the dotfiles repo is removed. Real files and\n" +
			"directories are never touched; foreign symlinks, missing dests and the Zed\n" +
			"copy entry are skipped and reported on stderr (dotf: unlink: skip <dest>:\n" +
			"<reason>); under --all, missing dests and the copy entry are only counted in\n" +
			"the summary. No backup is taken: a symlink holds no data.\n" +
			"\n" +
			"--restore puts back each unlinked dest from the newest manifest backup that\n" +
			"holds it, through dotf backup restore's safety checks; a dest with no backup\n" +
			"is left unlinked and named on stderr. --dry-run previews everything.\n" +
			"\n" +
			"stdout carries unlink.remove=, unlink.skip= and unlink.restore= lines (sorted\n" +
			"dests; dry-run=true header on a preview); stderr ends with a\n" +
			"\"dotf: unlink summary: removed=N skipped=N restored=N\" line.\n" +
			"\n" +
			"Exit codes: 0 ok, 1 failure, 2 usage error or unknown dest.",
		examples: []string{
			"dotf unlink .bashrc .zshrc",
			"dotf unlink ~/.config/nvim --restore",
			"dotf unlink --all --dry-run",
			"dotf unlink --all --restore",
		},
		setFlags: func(fs *flag.FlagSet) { setUnlinkFlags(fs) },
	},
	{
		name:    "backup",
		summary: "List, restore, and prune the symlink backup dirs",
		usage:   "dotf backup <list|restore|prune> [args] [flags]",
		long: "Manage the ~/.config/dotfiles_backup_<epoch>[_N] dirs that link, apply and\n" +
			"setup create when they replace real files. Each dir carries a\n" +
			".dotf-backup.json manifest recording every backed-up $HOME-relative path.\n" +
			"\n" +
			"list prints every backup dir newest first (id, created time, entry count,\n" +
			"size). Dirs without a readable manifest are not backup sets: no verb lists,\n" +
			"restores or prunes them.\n" +
			"\n" +
			"restore <id> [path...] copies the manifest entries (or just the named\n" +
			"paths) back into $HOME. A missing dest or a symlink is replaced; a real file\n" +
			"or directory is refused unless --force, which first backs that content up to\n" +
			"a NEW backup dir. Unsafe paths are refused. The backup dir\n" +
			"is copied from, never modified. --dry-run prints the plan.\n" +
			"\n" +
			"prune removes all but the newest --keep dirs (default 10), optionally only\n" +
			"those older than --older-than (Go duration or <N>d). It asks before deleting\n" +
			"unless --yes, and refuses non-interactively without --yes. Only\n" +
			"dotfiles_backup_<epoch>[_N] dirs are ever removed. If another dotf run is\n" +
			"using the backups, prune waits up to 10s, then exits 1 without deleting.\n" +
			"\n" +
			"Exit codes: 0 ok, 1 refusal or failure, 2 usage error.",
		examples: []string{
			"dotf backup list",
			"dotf backup list --json",
			"dotf backup restore 1729543200 --dry-run",
			"dotf backup restore 1729543200 .bashrc .zshrc",
			"dotf backup restore 1729543200 --force",
			"dotf backup prune --keep 5 --dry-run",
			"dotf backup prune --older-than 30d --yes",
		},
		setFlags: func(fs *flag.FlagSet) { setBackupFlags(fs) },
	},
	{
		name:    "sysconfig",
		summary: "Apply per-OS system config: hostname, timezone, locale, shell, firewall, ssh server",
		usage:   "dotf sysconfig [flags]",
		long: "Resolve the desired system configuration from flags and the manifest's\n" +
			"[sysconfig] table (flag > manifest > skip) and apply per-OS hostname,\n" +
			"timezone, locale, login shell, firewall, and ssh server via the sysconfig\n" +
			"engine's plan/apply split. The apply path is gated behind an interactive\n" +
			"confirmation unless --yes is given, and refuses to apply non-interactively\n" +
			"without --yes. --dry-run previews the plan and never primes sudo.\n" +
			"--json prints one report document and never prompts, so it needs --yes or\n" +
			"--dry-run.",
		examples: []string{
			"dotf sysconfig --dry-run",
			"dotf sysconfig --dry-run --json",
			"dotf sysconfig --ssh-server on --dry-run",
			"dotf sysconfig --timezone America/New_York --yes",
			"dotf sysconfig --hostname workstation --firewall ufw --yes",
		},
		setFlags: func(fs *flag.FlagSet) { setSysconfigFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "apply",
		summary: "Run the full provisioning pipeline end to end",
		usage:   "dotf apply [flags]",
		long: "Run the full provisioning pipeline end to end in PRD order: identity\n" +
			"sysconfig, packages, symlinks, plasma, t3, then firewall and ssh server. The plasma\n" +
			"phase is opt-in via --plasma and is a no-op off Linux; the t3 phase is opt-in\n" +
			"via --t3 and is a no-op when T3 Code is not installed. Boolean flags mirror\n" +
			"bootstrap.sh environment twins (NON_INTERACTIVE, FORCE_INSTALL, ENABLE_GAMING,\n" +
			"HYPRLAND, SNAPPER, PLASMA, T3). Without --headless/--force on a terminal it\n" +
			"drops into the guided wizard; non-interactively it refuses unless headless. --dry-run composes the\n" +
			"plan and never primes sudo. The symlink phase backs up every real file it\n" +
			"replaces into ~/.config/dotfiles_backup_<epoch> (flag-only --no-backup opts\n" +
			"out); recover with dotf backup restore <id>.\n\n" +
			"The packages phase installs the default set (the automatic members of the\n" +
			"default intents, base and dev) when headless; each --intent selects that\n" +
			"intent instead, and in the wizard preselects it. --gaming adds the gaming\n" +
			"intent. Optional intent members are offered, never installed on their own:\n" +
			"--with <name> adds one package and --all adds every optional member of the\n" +
			"selected intents. --only selects exactly the named packages and --skip\n" +
			"excludes names last. --dry-run never opens the wizard: it previews the set\n" +
			"a headless apply with the same flags would install.\n\n" +
			"--json prints one report document (phases and failures) instead of the result\n" +
			"lines and never prompts, so it needs --headless or --dry-run.\n\n" +
			"Exit codes:\n" +
			"0 converged, 1 completed-with-failures, 2 usage error, 3 hard abort.",
		examples: []string{
			"dotf apply",
			"dotf apply --headless",
			"dotf apply --dry-run",
			"dotf apply --dry-run --json",
			"dotf apply --headless --gaming --snapper",
			"dotf apply --dry-run --intent ai --all",
			"dotf apply --headless --with obsidian",
		},
		setFlags: func(fs *flag.FlagSet) { setApplyFlags(fs) },
	},
	{
		name:    "lock",
		summary: "Resolve and record pinned-artifact checksums into manifest/dotf.lock",
		usage:   "dotf lock [flags]",
		long: "Resolve every pinnable package (github-release, checksummed script-url) for\n" +
			"the target platform(s), download each artifact, hash it, and write the frozen\n" +
			"tag/asset/binary/sha256/os/arch to manifest/dotf.lock as deterministic TOML.\n" +
			"Rolling managers and setup-step scripts are intentionally floating and are\n" +
			"never locked. The host is the only target by default (you can only checksum\n" +
			"what you can download); --platform adds more (os is one of arch, debian,\n" +
			"linux, macos, redhat, suse, windows, wsl; arch is amd64, arm64 or arm). Each\n" +
			"target is its os/arch with the OS's native package manager, whatever host\n" +
			"runs the command, so the lock never depends on the writer's host.\n" +
			"--check re-resolves every os/arch\n" +
			"the committed lock records (plus any --platform) and diffs against it\n" +
			"without writing, exiting 1 on drift and naming the dotf lock --platform ...\n" +
			"command that refreshes it; go.yml runs it as the CI freshness gate. --dry-run\n" +
			"prints the resolved artifacts without writing.\n" +
			"With --manifest or $DOTF_MANIFEST the lock is the dotf.lock next to that\n" +
			"manifest, the same file install, apply, setup and status read; --lock\n" +
			"overrides it.\n" +
			"Per-package resolution failures are non-fatal; the run exits 1 if any failed.\n" +
			"The host's own target is always the one consulted at install time; a\n" +
			"--platform record for a different OS family is recorded but not yet honored\n" +
			"until release-OS token normalization lands.",
		examples: []string{
			"dotf lock",
			"dotf lock --check",
			"dotf lock --dry-run --json",
			"dotf lock --only some-tool",
		},
		setFlags: func(fs *flag.FlagSet) { setLockFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "self-update",
		summary: "Update, pin, or roll back the dotf binary in place",
		usage:   "dotf self-update [flags]",
		long: "Discover the latest published dotf release on GitHub, download the release\n" +
			"tarball for this host, verify it against the release checksums.txt with the\n" +
			"same SHA-256 contract bootstrap.sh uses, and atomically replace the running\n" +
			"binary (same-directory temp file + rename). Scoped to the dotf binary ONLY -\n" +
			"it never resolves the manifest or touches manifest-declared tools, so there is\n" +
			"deliberately no --manifest flag. Linux and macOS only; Windows is deferred and\n" +
			"fails fast. --check reports whether an update exists and writes nothing;\n" +
			"--dry-run additionally resolves the target path without downloading; --force\n" +
			"replaces even when already current, newer, or an unparseable dev build.\n" +
			"--version vX.Y.Z installs that release instead of the latest, including an\n" +
			"older one. The replaced binary is kept next to the new one as dotf.prev, and\n" +
			"--rollback swaps the two without network access; run it again to undo it. When\n" +
			"the new binary does not start, or is a release without --rollback, run\n" +
			"dotf.prev self-update --rollback instead. A download fails when the server\n" +
			"sends nothing for 60 seconds. Exits 0 when updated, rolled back, already\n" +
			"current, or reporting; 1 on a download/checksum/replace failure, permission\n" +
			"denial, unsupported OS, a dev build without --force, or no dotf.prev to roll\n" +
			"back to; 2 on usage errors; 130 when interrupted (the binary is unchanged).",
		examples: []string{
			"dotf self-update",
			"dotf self-update --check",
			"dotf self-update --dry-run",
			"dotf self-update --force",
			"dotf self-update --version v1.0.0",
			"dotf self-update --rollback",
		},
		setFlags: func(fs *flag.FlagSet) { setSelfUpdateFlags(fs) },
	},
	{
		name:    "setup",
		summary: "Run a named setup module's ordered, typed steps",
		usage:   "dotf setup <domain> [flags]",
		long: "Resolve the manifest and run the named [[module]]'s ordered steps through the\n" +
			"shipped engines: a custom-script step runs a contained setup script, a pkg\n" +
			"step ensures a manifest package is installed (probe-gated, idempotent), and a\n" +
			"symlink step provisions a built-in link-table entry. Steps are typed and\n" +
			"closed (symlink/pkg/sysconfig/custom-script), so setup cannot execute arbitrary\n" +
			"shell. Sysconfig steps are not yet wired and fail that step fast. Step failures\n" +
			"are collected non-fatally into a run-wide summary. --dry-run prints the ordered\n" +
			"step plan and never primes sudo; executing non-interactively requires --yes.\n" +
			"All symlink steps of one run share a single backup dir, named once on stderr\n" +
			"(recover with dotf backup restore <id>). --json prints one report document\n" +
			"instead of the result lines.\n" +
			"Exit codes: 0 converged, 1 step failures, 2 usage, 3 hard abort (sudo prime\n" +
			"failure), 130 interrupted (Ctrl+C, SIGTERM or SIGHUP while steps run).",
		examples: []string{
			"dotf setup fingerprint",
			"dotf setup onedrive --dry-run",
			"dotf setup onedrive --dry-run --json",
		},
		setFlags: func(fs *flag.FlagSet) { setSetupFlags(fs); setNoUserConfigFlag(fs) },
	},
	{
		name:    "plasma",
		summary: "Manage the curated KDE Plasma 6 configuration set",
		usage:   "dotf plasma <export|apply|diff|status> [flags]",
		long: "Manage a curated subset of KDE Plasma 6 configuration as repo-tracked data.\n" +
			"export captures the live desktop into plasma/files/, stripping volatile state\n" +
			"(machine UUIDs, monitor identifiers, window geometry, migration ledgers) so\n" +
			"nothing machine-local reaches git. apply merges the repo's keys back into the\n" +
			"live files: every repo key is written and every live-only key is preserved, so\n" +
			"an apply is never a blind overwrite. diff reports per-key drift in both\n" +
			"directions and exits 1 when any file differs (the CI convergence check);\n" +
			"status summarises presence and drift counts. diff separates the live-only keys\n" +
			"that nothing explains (plasma.only-live, i.e. unmanaged state) from the ones\n" +
			"export strips by design, which are hidden unless --show-volatile is given;\n" +
			"neither kind counts as drift or affects the exit code. All INI work is a native\n" +
			"Go KConfig codec - no kwriteconfig6 subprocesses - and the managed set is a\n" +
			"built-in table, so there is deliberately no --manifest flag. The repo holds\n" +
			"copies, not symlink targets, so experimenting in System Settings never dirties\n" +
			"the worktree; --link opts into symlinking per run and --unlink is its inverse,\n" +
			"replacing each symlink with a real file again. Neither happens by accident: a\n" +
			"plain apply leaves a linked file exactly as it is, and switching INTO link mode\n" +
			"needs --backup (it discards live-only keys) or --dry-run to preview the refusal.\n" +
			"Linux only. apply confirms before writing unless --yes, and --reload (opt-in)\n" +
			"restarts the affected KDE components afterwards - without it the exact commands\n" +
			"are printed instead.",
		examples: []string{
			"dotf plasma status",
			"dotf plasma diff --json",
			"dotf plasma diff --show-volatile",
			"dotf plasma export --dry-run",
			"dotf plasma apply --backup --yes",
			"dotf plasma apply --unlink --yes",
			"dotf plasma apply --recommended --reload --yes",
		},
		setFlags: func(fs *flag.FlagSet) { setPlasmaFlags(fs) },
	},
	{
		name:    "t3",
		summary: "Sync T3 Code settings between machines",
		usage:   "dotf t3 <export|apply|diff|status> [flags]",
		long: "Sync the portable part of T3 Code's settings.json and client-settings.json as\n" +
			"repo-tracked data. A built-in allowlist decides which keys travel: machine state,\n" +
			"credentials, switches that widen access to this machine, and every key the\n" +
			"table does not know stay where they are. export writes t3/files/ from the live\n" +
			"files; apply merges the repo's values into them per key, never deleting or\n" +
			"overwriting anything else; diff reports the values apply would change and exits\n" +
			"1 when there are any; status summarises presence, drift, and unmanaged keys.\n" +
			"\n" +
			"apply refuses to write while the T3 Code desktop app is running (or the process\n" +
			"list is unreadable), because the app writes\n" +
			"its own copy of the client settings back; --force overrides. A running server\n" +
			"picks up settings.json by itself. apply confirms before writing unless --yes,\n" +
			"and backs up every file it changes into ~/.config/dotfiles_backup_<epoch>\n" +
			"(--no-backup opts out; recover with dotf backup restore <id>).\n" +
			"\n" +
			"keybindings.json, keybindings-migrations and themes/ are symlinked by dotf link\n" +
			"when ~/.t3/userdata exists.",
		examples: []string{
			"dotf t3 status",
			"dotf t3 diff --json",
			"dotf t3 export --dry-run",
			"dotf t3 apply --dry-run",
			"dotf t3 apply --yes",
		},
		setFlags: func(fs *flag.FlagSet) { setT3Flags(fs) },
	},
	{
		name:    "deb",
		summary: "Convert a Debian .deb into a pacman package (Arch hosts)",
		usage:   "dotf deb <url|path> [flags]",
		long: "Convert a Debian package into a pacman-installable Arch package with debtap,\n" +
			"verifying it at every stage. The argument is an https URL or a filesystem\n" +
			"path; plaintext http is refused. Requires a pacman-based host with debtap,\n" +
			"bsdtar and pkgfile installed and debtap's translation database populated.\n" +
			"Each of those preconditions is checked up front and, when it has a known\n" +
			"fix, the exact command is explained and offered before anything runs.\n" +
			"\n" +
			"The input is identified as a .deb by its ar header rather than its file\n" +
			"extension, its SHA-256 is always reported, and --sha256 verifies it against an\n" +
			"expected digest before anything else runs. If the package name already exists\n" +
			"in the official repositories the run stops unless --force is given, because a\n" +
			"converted .deb shadows the native package and never receives updates; an AUR\n" +
			"match only warns. The built package is inspected via its own .PKGINFO and its\n" +
			"translated dependencies are checked with pacman -T, which reports\n" +
			"debtap's approximate Debian-to-Arch mapping failures as warnings.\n" +
			"\n" +
			"Conversion alone changes nothing on the host. --install additionally installs\n" +
			"the result, prompting first unless --yes is given, and then confirms with\n" +
			"pacman what was actually registered and how many files it owns. Installing\n" +
			"runs the package's install scripts as root. Without a terminal, --install\n" +
			"requires --yes and otherwise refuses rather than installing unattended.\n" +
			"\n" +
			"The command refuses to run as root: only the install step elevates, and it\n" +
			"invokes sudo itself. --keep retains the staged input and the debtap work\n" +
			"directory and reports both paths.",
		examples: []string{
			"dotf deb ./slack-desktop.deb",
			"dotf deb https://example.com/app.deb --sha256 9f2b...",
			"dotf deb ./app.deb --out-dir ~/pkgs",
			"dotf deb ./app.deb --install",
			"dotf deb ./app.deb --install --yes",
			"dotf deb ./app.deb --dry-run",
		},
		setFlags: func(fs *flag.FlagSet) { setDebFlags(fs) },
	},
	{
		name:    "rc",
		summary: "Run Claude Code Remote Control servers for a list of repos in Herdr",
		usage:   "dotf rc <list|add|remove|up|down|status|enable|disable> [flags]",
		long: "Keep one Claude Code Remote Control server (claude remote-control) running per\n" +
			"repo, each in an \"rc\" tab of that repo's Herdr workspace. A server is tied to\n" +
			"the directory it starts in, so one per repo keeps that repo's settings, MCP\n" +
			"servers, hooks and git worktrees. The repo list is user-local, in\n" +
			"${XDG_CONFIG_HOME:-~/.config}/dotf/rc.toml (--config overrides), and add/remove\n" +
			"edit it; the first add writes explicit defaults: permission_mode=auto,\n" +
			"allow_bypass=true, spawn=worktree, and env DO_NOT_TRACK=0. add accepts per-repo\n" +
			"--name, --profile, --permission-mode and --spawn.\n" +
			"\n" +
			"A [profile.<name>] table in rc.toml names a Claude subscription by its config\n" +
			"dir (config_dir, exported as CLAUDE_CONFIG_DIR) with its own permission_mode,\n" +
			"allow_bypass, spawn and env; a repo picks one with profile = '<name>'. Repos\n" +
			"without one use the implicit default profile \"claude\" (the top-level keys).\n" +
			"A profile's [profile.<name>.permissions] allow/deny/ask lists are synced by up\n" +
			"into <config_dir>/settings.json (other keys kept), because spawned sessions\n" +
			"read that file and do not receive --settings.\n" +
			"\n" +
			"up starts the Herdr server if needed, then per repo ensures a workspace and an\n" +
			"rc tab and types the claude command into it (through `command`, so a shell\n" +
			"alias for claude cannot change its flags). If a server is already running in\n" +
			"the repo, up asks before stopping it (SIGTERM, then SIGKILL after 5s) and\n" +
			"starting a new one; --yes restarts without asking, and without a terminal and\n" +
			"without --yes the running server is kept. --dry-run prints the plan and each\n" +
			"command without touching Herdr or any process. down is the inverse: it stops\n" +
			"every server running in a configured repo and closes the repo's rc tab, after\n" +
			"one confirmation (--yes skips it; without a terminal it refuses). It never\n" +
			"starts Herdr and never touches a directory that is not a configured repo.\n" +
			"status reports which repos have a running server and the service state.\n" +
			"\n" +
			"enable installs a systemd user unit (dotf-rc.service, Linux) that runs\n" +
			"`dotf rc up` at login and `dotf rc down --yes` when stopped; --now also starts\n" +
			"it. disable removes it (with --now it stops it first, bringing the servers\n" +
			"down). Without the service, run `dotf rc up` by hand after boot. Neither verb touches a unit file dotf did not write unless --force.",
		examples: []string{
			"dotf rc add ~/.config/dotfiles ~/Projects/github.com/me/app",
			"dotf rc add ~/work/api --name api --permission-mode acceptEdits",
			"dotf rc add ~/work/crm --profile work",
			"dotf rc list",
			"dotf rc up --dry-run",
			"dotf rc up",
			"dotf rc up --only api --yes",
			"dotf rc down --dry-run",
			"dotf rc down --yes",
			"dotf rc status --json",
			"dotf rc enable --now",
			"dotf rc remove app",
		},
		setFlags: func(fs *flag.FlagSet) { setRcFlags(fs) },
	},
	{
		name:    "omarchy",
		summary: "Replace Omarchy built-in tools (screenshots: Satty), set capture folders, pin shell plugins and themes",
		usage:   "dotf omarchy <group> <verb> [tool|dir] [flags]",
		long: "Swap one of Omarchy's built-in desktop tools for another without editing any\n" +
			"file Omarchy owns. Each replaceable feature is a GROUP with its own verbs, so\n" +
			"features never collide: `dotf omarchy <group> <verb>`. Groups: screenshot\n" +
			"(alias ss), with the verbs use, restore, path and status; plugins and themes,\n" +
			"each with the verbs export, apply and status.\n" +
			"\n" +
			"`screenshot use satty` replaces Omarchy's screenshot tool (omasnap)\n" +
			"with grim/slurp capture plus the Satty annotation editor: it installs the\n" +
			"missing packages (satty grim slurp wl-clipboard jq) with sudo pacman after one\n" +
			"confirmation (--yes skips it and passes --noconfirm; without a terminal and\n" +
			"without --yes it refuses), writes the capture script\n" +
			"${XDG_DATA_HOME:-~/.local/share}/dotf/omarchy/bin/dotf-capture-satty, generates\n" +
			"~/.config/hypr/dotf-omarchy.lua (loaded last from the dotfiles hypr/bindings.lua)\n" +
			"that rebinds PRINT, SUPER+CTRL+ALT+C, CTRL+SHIFT+4/5/6, SHIFT+PRINT and\n" +
			"CTRL+PRINT to it, and points the Omarchy menu's Screenshot row at it through a\n" +
			"marker-delimited block in ~/.config/omarchy/extensions/omarchy-menu.jsonc.\n" +
			"Screen recording stays Omarchy's own. `screenshot restore` undoes the swap\n" +
			"(--uninstall also removes the satty package).\n" +
			"\n" +
			"`screenshot path [DIR]` sets the screenshot folder and --video-path the\n" +
			"recording folder for whichever tool is active, Omarchy's or Satty (--reset:\n" +
			"~/Pictures/Screenshots and ~/Videos); with no change it prints the current\n" +
			"folders. use also takes --path/--video-path. The single source of truth is\n" +
			"the shell-sourceable\n" +
			"${XDG_CONFIG_HOME:-~/.config}/dotf/omarchy.env, which the capture script reads\n" +
			"at every run. Every write is atomic and a re-run is byte-identical. Unless\n" +
			"--no-reload, the configured state is applied live inside a Hyprland session,\n" +
			"also on a re-run that changes no file (hyprctl reload,\n" +
			"dbus-update-activation-environment, omarchy-menu refresh, and\n" +
			"omarchy-restart-shell when the session's folders are stale), each step\n" +
			"best-effort. Under --json, pacman's output goes to stderr.\n" +
			"--dry-run prints the plan (dry-run=true first) and changes nothing. status\n" +
			"reports the state and any drift (a missing or outdated generated file, the\n" +
			"bindings hook absent, a package missing); `dotf doctor` warns on the same.\n" +
			"\n" +
			"`plugins` keeps the Omarchy shell plugins installed from git the same on every\n" +
			"host: the list omarchy/plugins.json in this repo records each plugin's id,\n" +
			"https URL, full commit, whether it is enabled and its bar position.\n" +
			"`plugins export` writes it from this host's git checkouts in\n" +
			"~/.config/omarchy/plugins (the running shell says what is enabled; it refuses,\n" +
			"writing nothing, for a checkout with local changes or a commit that is not\n" +
			"pushed; --prune also drops listed plugins that are not installed here;\n" +
			"--dry-run prints the would-be list). `plugins apply` shows the plan (id, URL,\n" +
			"commit, action), asks once (--yes skips it; without a terminal and without\n" +
			"--yes it refuses; --force also resets a plugin that is ahead of or has diverged\n" +
			"from its pin, dropping its commits after the pin: the plan shows the old HEAD\n" +
			"and how to go back to it) and then clones, fast-forwards and enables each plugin at its\n" +
			"pinned commit. These plugins run unsandboxed in the shell, so the prompt says\n" +
			"so. One plugin's failure or refusal does not stop the others but makes the exit\n" +
			"code 1; without a running shell nothing is enabled, with a warning. --dry-run\n" +
			"prints the plan (dry-run=true first) and changes nothing. `plugins status` is\n" +
			"read-only: per plugin its state (ok, missing, behind, ahead, diverged, differs\n" +
			"for a pin the checkout does not have, modified, wrong-url, not-git) and whether\n" +
			"the shell has it enabled, the git plugins installed but not in the list, and the\n" +
			"drift count, and says how to settle each difference; drift exits 0.\n" +
			"\n" +
			"`themes` does the same for themes: omarchy/themes.json records each theme\n" +
			"installed from git in ~/.config/omarchy/themes (name, https URL, full commit),\n" +
			"and the theme in use as `current` (a built-in theme in use is listed by name).\n" +
			"`themes export` writes it (it refuses, writing nothing, for a checkout with\n" +
			"local changes or an unpushed commit; themes that are not git checkouts are\n" +
			"skipped and named; --prune and --dry-run as for plugins). `themes apply` shows\n" +
			"the plan, asks once (--yes skips it), clones missing themes and fast-forwards\n" +
			"ones that are behind, each at its pin; --force also resets an ahead or diverged\n" +
			"checkout, showing the HEAD it drops. When the theme in use changed it runs\n" +
			"`omarchy theme refresh`; --set-current also switches to the list's current\n" +
			"theme with `omarchy theme set`, never to one that is not at its pin. It never\n" +
			"removes a theme or touches local edits. `themes status` is read-only: per theme\n" +
			"its state (the plugins states, or ok/unavailable/shadowed for a built-in), the\n" +
			"current\n" +
			"theme listed and here, unlisted git themes and the drift count; drift exits 0.\n" +
			"\n" +
			"Omarchy hosts only (exit 1 elsewhere); refuses to run as root.",
		examples: []string{
			"dotf omarchy screenshot use satty --dry-run",
			"dotf omarchy ss use satty --path ~/Dropbox/Screenshots",
			"dotf omarchy ss path ~/Dropbox/Screenshots --video-path ~/Dropbox/Recordings",
			"dotf omarchy ss path",
			"dotf omarchy ss path --reset",
			"dotf omarchy ss status --json",
			"dotf omarchy screenshot restore --uninstall",
			"dotf omarchy plugins status",
			"dotf omarchy plugins export --dry-run",
			"dotf omarchy plugins export --prune",
			"dotf omarchy plugins apply --dry-run",
			"dotf omarchy plugins apply --yes",
			"dotf omarchy themes status",
			"dotf omarchy themes export",
			"dotf omarchy themes apply --dry-run",
			"dotf omarchy themes apply --set-current",
		},
		setFlags: func(fs *flag.FlagSet) { setOmarchyFlags(fs) },
	},
	{
		name:    "orca",
		summary: "Back up and sync Orca IDE settings through the repo",
		usage:   "dotf orca <export|apply|diff|status> [flags]",
		long: "Sync Orca IDE preferences between machines. Orca keeps settings in SQLite\n" +
			"(<userData>/profiles/<id>/profile-state.db; userData is ~/.config/orca on Linux,\n" +
			"~/Library/Application Support/orca on macOS, ORCA_USER_DATA_PATH overrides), so\n" +
			"dotf reads and writes the settings and ui documents through a governed key\n" +
			"table: portable preferences sync, while accounts, credentials, telemetry ids,\n" +
			"device and host ids, migration markers and window state never leave the\n" +
			"machine. Keys the table does not know are reported as unmanaged and skipped.\n" +
			"\n" +
			"export writes orca/files/{settings,ui}.json (keys sorted, $HOME rewritten to ~)\n" +
			"plus meta.json, and copies ~/.orca/keybindings.json to orca/keybindings.json.\n" +
			"diff and status are read-only and safe while Orca runs: they read a private\n" +
			"copy of the DB. diff exits 1 on drift. apply merges the repo keys into the live\n" +
			"documents per key (live-only keys are kept), refuses while Orca or its server\n" +
			"holds the profile (orcad.lock or an open DB handle), backs the DB up into a\n" +
			"dotf backup set first (--no-backup skips), keeps content_hash and revision\n" +
			"valid, and verifies the write. On a profile Orca has never opened, apply\n" +
			"seeds it through Orca's first-launch import file (orca-data.json) instead.\n" +
			"A repo key that is not a managed preference makes apply refuse.",
		examples: []string{
			"dotf orca status",
			"dotf orca diff --json",
			"dotf orca export --dry-run",
			"dotf orca apply --dry-run",
			"dotf orca apply --yes",
		},
		setFlags: func(fs *flag.FlagSet) { setOrcaFlags(fs) },
	},
	{
		name:    "completion",
		summary: "Generate a shell completion script (bash, zsh, or fish)",
		usage:   "dotf completion [shell] [flags]",
		long: "Generate a completion script for the given shell and print it to stdout, or\n" +
			"with --install write it into that shell's standard completion directory. The\n" +
			"shell is bash, zsh, or fish; when omitted it is detected from $SHELL. Install\n" +
			"targets follow the XDG base directories: bash-completion's user dir, a zsh\n" +
			"$fpath site-functions dir, or fish's completions dir. --install refuses to\n" +
			"overwrite an existing script unless --force is given, and --dry-run reports the\n" +
			"target path without writing. The command and flag set is generated from this\n" +
			"same help registry, so completions never drift from the real CLI.",
		examples: []string{
			"dotf completion zsh",
			"dotf completion bash --install",
			"dotf completion fish --install --force",
			"dotf completion zsh --install --dry-run",
		},
		setFlags: func(fs *flag.FlagSet) { setCompletionFlags(fs) },
	},
	{
		name:    "help",
		summary: "Show global help, or detailed help for a command",
		usage:   "dotf help [command]",
		long: "Show global help, or detailed help for a specific command. Equivalent to the\n" +
			"global --help/-h flags, and to \"<command> --help\" for per-command help.",
		examples: []string{
			"dotf help",
			"dotf help apply",
		},
	},
}
