package orca

import "path"

// Class decides what export, diff and apply do with one key path of a managed
// profile-state domain.
type Class int

const (
	// ClassUnmanaged is the zero value: a key no rule matches. Export drops it,
	// apply never writes it, and diff/status count it so a key a new Orca
	// release adds is reviewed before it starts syncing.
	ClassUnmanaged Class = iota
	// ClassSync is a portable preference: exported verbatim, applied per key.
	ClassSync
	// ClassPath is a portable preference holding a filesystem path. Export
	// rewrites a leading $HOME to "~"; apply expands it back.
	ClassPath
	// ClassLocal is machine-local state: window geometry, host or repo IDs,
	// one-time migration markers, dismissed notices. Never exported, never
	// applied; diff does not count it as unmanaged.
	ClassLocal
	// ClassSecret is an account, credential, token or telemetry identifier.
	// Never exported, and apply refuses a repo file that carries one.
	ClassSecret
)

// String names the class for reports.
func (c Class) String() string {
	switch c {
	case ClassSync:
		return "sync"
	case ClassPath:
		return "path"
	case ClassLocal:
		return "local"
	case ClassSecret:
		return "secret"
	default:
		return "unmanaged"
	}
}

// NeedsReview reports whether key matches one of d.Review.
func (d Domain) NeedsReview(key string) bool {
	for _, g := range d.Review {
		if ok, err := path.Match(g, key); err == nil && ok {
			return true
		}
	}
	return false
}

// Managed reports whether export writes the key and apply may set it.
func (c Class) Managed() bool { return c == ClassSync || c == ClassPath }

// Rule classifies every key path that matches Pattern. Patterns are path.Match
// globs over a key path: a top-level key ("terminalFontSize") or, under a
// Split parent, "parent.child" ("notifications.customSoundPath").
type Rule struct {
	Pattern string
	Class   Class
}

// Domain is one managed profile_state_documents row.
type Domain struct {
	// Name is the row's domain column and the repo file stem
	// (orca/files/<Name>.json).
	Name string
	// DomainVersion is the domain_version this table was written against.
	// apply refuses a live row with a different version, since the payload's
	// shape may have changed under the rules.
	DomainVersion int
	// Split lists object-valued top-level keys classified per child key rather
	// than as a whole, because they mix portable preferences with secrets or
	// host caches (telemetry.installId next to telemetry.optedIn).
	Split []string
	// Rules are evaluated in order and the first match wins, so every strip
	// rule sits ahead of the broad sync globs it carves out of.
	Rules []Rule
	// Review globs mark synced keys that relax a safety prompt or trust
	// boundary. apply lists every one it changes, so a repo edit that turns
	// one off is visible at the confirmation, not silent.
	Review []string
	// HostItems lists, per synced array key, the "id" of elements Orca
	// generates from the host itself. Export and diff ignore them; apply keeps
	// the live ones.
	HostItems map[string][]string
}

// DefaultDomains returns the governed table: the settings and ui domains of an
// Orca profile. Every other domain (projects, repos, worktrees, sessions, SSH
// targets, automations) is never read or written.
//
// GOVERNED: the table decides what leaves the machine. TestDefaultDomains_Golden
// locks the classification of a representative key set, so loosening a rule
// shows up in review as a golden change.
func DefaultDomains() []Domain {
	return []Domain{settingsDomain(), uiDomain()}
}

func settingsDomain() Domain {
	secret := globs(ClassSecret,
		// Accounts and credentials.
		"opencodeSessionCookie", "opencodeGoApiKey", "opencodeWorkspaceId",
		"minimaxGroupId", "claudeManagedAccounts", "codexManagedAccounts",
		"active*ManagedAccountId*", "pausedAccounts", "providerAccountOrder", "httpProxyUrl", "jiraIssueKeyCasing",
		// Free-form env, args and command overrides can carry tokens.
		"agentDefaultEnv", "agentDefaultArgs", "agentCmdOverrides",
		"nativeChatShellEnvironmentVariables",
		// telemetry.installId identifies the install; the whole block stays.
		"telemetry.*",
		// Defensive name globs for keys a future release adds.
		"*SessionLink*", "*[Cc]redential*", "*[Cc]ookie*", "*[Tt]oken*", "*[Ss]ecret*", "*[Pp]assword*", "*ApiKey",
		"*[Aa]pi[Kk]ey*", "*[Aa]uth*", "*[Pp]assphrase*", "*[Ee]mail*", "*[Pp]roxy*",
		"*ApiKey?*",
	)
	local := globs(ClassLocal,
		// Machine, device and host identity or paths.
		"machineName", "activeRuntimeEnvironmentId", "localAccountRuntime",
		"workspaceDirHistory", "floatingTerminalTrustedCwds", "devPluginPaths",
		"androidSdkPath", "mobileEmulator*", "mobilePairing*", "mobileAutoRestoreFitMs",
		"voice.microphoneDevice*", "voice.modelsDir", "voice.openAiApiKeyConfigured",
		"notifications.customSoundPath", "terminalDefaultShell",
		"httpProxyBypassRules", "nodeDistMirrorUrl", "electronHttp1CompatibilityMode",
		"minimaxEndpoint", "minimaxUsageModels", "zcodePlanSite",
		"defaultWorktreeHostId", "giteaApiBaseUrl",
		// Windows and WSL only.
		"terminalWindows*", "localWindowsRuntimeDefault", "*WslDistro",
		"wslDriveLegacyGitRepoIds",
		// State and per-host caches.
		"githubProjects", "pluginConsents",
		// Auto-deletes workspaces: a "delete" policy synced onto a machine with
		// different repos would remove work there. Each host opts in itself.
		"workspaceCleanupPolicy", "nativeChatSessionOptions",
		"defaultRepoSelection", "defaultLinearTeamSelection", "agentLaunchChoices",
		"commitMessageAi.discoveredModels*", "commitMessageAi.*ByHost",
		"sourceControlAi.discoveredModels*", "sourceControlAi.*ByHost",
		// Free-form commands, prompts and templates: they run code or carry
		// arbitrary text (pasted env vars, tokens), so they neither leave the
		// machine nor arrive from a repo anyone with push access can change.
		"openInApplications", "terminalQuickCommands",
		"commitMessageAi.customAgentCommand", "commitMessageAi.customPrompt",
		"sourceControlAi.customAgentCommand", "sourceControlAi.customPrompt",
		"sourceControlAi.instructionsByOperation", "sourceControlAi.actions",
		"sourceControlAi.launchActionDefaults",
		// One-time migration and prompt markers: each install manages its own.
		"*Migrated", "*Migrated?*", "*MigrationApplied", "*Defaulted*",
		"*KeybindingSeed", "agentDefaultSurfaceChosen", "claudeCodeThemeSyncOffer",
		"localBaseRefSuggestionDismissed", "openLinksInAppPreferencePrompted",
		// Rollout flags Orca sets per install to decide what it offers.
		"floatingWorkspaceInSettings", "worktreeCardStyleInSettings",
		"workspaceBoardAvailable", "orcaChatHistoryNoticeEligible",
	)
	sync := globs(ClassSync,
		// Appearance.
		"theme", "pluginAppTheme*", "editorTheme*", "pluginIconTheme", "leftSidebar*",
		"uiLanguage", "appIcon", "appFontFamily", "reduceVisualEffects",
		"windowBackgroundBlur", "compactWorktreeCards",
		// Editor, markdown, diff, source control.
		"editor*", "markdown*", "richMarkdownSpellcheckEnabled", "diff*",
		"combinedDiffFileTreeVisibleByDefault", "sourceControl*", "prAutoRefresh",
		"prBotAuthorOverrides", "showGitIgnoredFiles", "followSymlinkedDirectories",
		"commitMessageAi.*", "sourceControlAi.*",
		// Terminal (Windows-only terminal keys are carved out above).
		"terminal*", "primarySelectionMiddleClickPaste", "floatingTerminal*",
		// Agents and chat.
		"nativeChat*", "agentDefaultSurface", "defaultTuiAgent", "disabledTuiAgents",
		"agentPermission*", "agentStatusHooksEnabled", "agentWorkspaceTrustEnabled",
		"agentHibernationIdleMs", "agentSkillSharingEnabled", "antigravity*",
		"claudeAgentTeamsMode", "claudeCodeThemeSync", "claudeOAuthUsageEnabled",
		"claudeSubagentNavigationEnabled", "codexSharedServerWarning",
		"codexTerminalServerIsolation", "orchestration*", "nestedWorkerMaxDepth",
		"agentBrowserUseEnabled", "aiVaultSearch", "botsEnabled", "promptCache*", "keepComputerAwakeWhileAgentsRun",
		// Workspaces and tasks.
		"nestWorkspaces", "worktreeVisibilityDefaults",
		"branchPrefix", "branchPrefixCustom", "autoRenameBranchFromWork",
		"refreshLocalBaseRefOnWorktreeCreate", "newWorkspaceSetupOnly",
		// Orca keeps these three consistent on load, so they travel together.
		"deleteChatHistoryWithWorkspace", "deleteOrcaChatsWithWorkspace",
		"deleteAgentTranscriptsWithWorkspace", "localhostWorktreeLabelsEnabled",
		"defaultTaskViewPreset", "defaultTaskSource", "visibleTaskProviders",
		"tabAutoGenerateTitle",
		// Window chrome, notifications, voice, confirmations.
		"rightSidebarOpenByDefault", "show*", "ctrlTabOrderMode",
		"minimizeToTrayOnClose", "linuxTilingWindowMode",
		"openLinksInApp*", "notifications.*", "voice.*", "skip*Confirm",
		"alwaysForceDelete*", "confirmClosePinnedTab",
		// Features and plugins.
		"experimental*", "automaticUpdates", "artifact*", "browser*",
		"pluginSystemEnabled", "disabledPlugins",
	)
	paths := globs(ClassPath, "workspaceDir", "floatingTerminalCwd")

	rules := append(secret, local...)
	// Path keys precede the sync globs that would otherwise claim them
	// ("floatingTerminal*").
	rules = append(rules, paths...)
	return Domain{
		Name:          "settings",
		DomainVersion: 1,
		Split:         []string{"commitMessageAi", "notifications", "sourceControlAi", "telemetry", "voice"},
		Review: []string{"agentPermission*", "agentWorkspaceTrustEnabled", "skip*Confirm", "alwaysForceDelete*",
			"pluginSystemEnabled", "terminalAllowOsc52Clipboard", "nativeChatPermissionMode", "automaticUpdates",
			"agentBrowserUseEnabled", "delete*WithWorkspace"},
		// On Linux Orca rewrites this palette from the desktop theme (Omarchy's
		// colors.toml) on every theme switch.
		HostItems: map[string][]string{"terminalCustomThemes": {"external:live"}},
		Rules:     append(rules, sync...),
	}
}

func uiDomain() Domain {
	secret := globs(ClassSecret,
		// Hook trust is a per-machine security decision.
		"trustedOrcaHooks", "*SessionLink*", "*[Cc]redential*",
		"*[Cc]ookie*", "*[Tt]oken*", "*[Ss]ecret*", "*[Pp]assword*",
	)
	local := globs(ClassLocal,
		"_*", "windowBounds", "windowMaximized", "last*", "activeView", "sidebarOpen",
		"rightSidebarOpen", "*ByWorktree", "*ByPaneKey", "filterRepoIds",
		"manualRepoOrder", "visibleWorkspaceHostIds", "workspaceHostOrder",
		"workspaceHostScope", "agentsVisibleHostIds", "agentsFilterRepoIds",
		"botsVisibleHostIds", "usageMachine", "activityMarkSeeds",
		"automationHostFilter", "collapsedGroups", "workspaceCleanup",
		"featureInteractions", "featureTipsSeenIds", "contextualTours*",
		"*Dismissed*", "dismissed*", "*NoticeSeen", "*NoticeShown", "*NoticePending", "*IntroSeen",
		"*HintHidden", "starNag*", "setupGuide*", "taskResumeState",
	)
	sync := globs(ClassSync,
		"sidebarWidth", "rightSidebarWidth", "rightSidebarTab", "rightSidebarExplorerView",
		"activityBarPosition", "markdownTocPanelWidth", "combinedDiffFileTreeWidth",
		"groupBy", "sortBy", "projectOrderBy", "sidebarProjectsFirst",
		"show*", "hide*", "alwaysShowDefaultBranchWorkspace", "agents*",
		"botSidebarView", "activityInboxStatusFilter", "worktreeCardProperties", "agentActivityDisplayMode",
		"workspaceStatuses", "workspaceBoard*", "syncTaskStatusFromWorkspaceBoard",
		"statusBarItems", "statusBarVisible", "statusBarUsage*", "usagePercentageDisplay",
		"uiZoomLevel", "editorFontZoomLevel", "browserDefaultZoomLevel",
	)
	return Domain{
		Name:          "ui",
		DomainVersion: 1,
		Rules:         append(append(secret, local...), sync...),
	}
}

func globs(c Class, patterns ...string) []Rule {
	rules := make([]Rule, len(patterns))
	for i, p := range patterns {
		rules[i] = Rule{Pattern: p, Class: c}
	}
	return rules
}
