// Package t3config syncs T3 Code's portable settings between machines through
// the dotfiles repo: export filters the live JSON files into t3/files/, apply
// merges the repo's values back into the live files without touching anything
// else. Which values travel is decided by the governed table in this file.
//
// The table is an ALLOWLIST. A path no rule names is never exported, so a key a
// future T3 release adds cannot leak machine state or credentials into a public
// repo; diff and status report it as unmanaged instead.
package t3config

import "strings"

// Class says what dotf does with a settings path.
type Class int

// Classes. ClassUnmanaged is the zero value on purpose: forgetting to classify
// a path must mean it stays on the machine.
const (
	// ClassUnmanaged is a path no rule names; it never leaves the machine.
	ClassUnmanaged Class = iota
	// ClassPortable values are exported and applied.
	ClassPortable
	// ClassHomePath values are portable only when written as "~" or "~/…".
	ClassHomePath
	// ClassURL values are portable only as a public, parameterless http(s) URL.
	ClassURL
	// ClassSearchEngine is portable unless "custom", which needs the local URL.
	ClassSearchEngine
	// ClassLocal values are machine state or widen access to this machine.
	ClassLocal
	// ClassSensitive values hold, or may hold, credentials.
	ClassSensitive
)

// Rule classifies one path. A "*" segment matches any single key.
//
// A rule is also the MERGE UNIT: the value at a matched path is compared and
// replaced whole, so T3's ATOMIC_SETTINGS_KEYS are one-segment rules, and maps
// that merge per entry spell the entry out with "*".
type Rule struct {
	Path  []string
	Class Class
}

// FileSpec is one managed file, relative to ~/.t3/userdata and t3/files/.
type FileSpec struct {
	Path  string
	Rules []Rule
	// Required maps a "*" map to the child every entry needs. T3 rejects the
	// whole document when an entry lacks it, so an incomplete entry is neither
	// exported nor created.
	Required map[string][]string
	// CreateMissing allows apply to create an absent live file. False for the
	// client file: its absence means the desktop app never ran here.
	CreateMissing bool
}

// DefaultFiles returns the managed files. The keys come from T3 Code 0.1.14's
// settings schemas (`t3 policy settings` lists the server half).
func DefaultFiles() []FileSpec {
	return []FileSpec{serverFile(), clientFile()}
}

func rules(class Class, paths ...string) []Rule {
	out := make([]Rule, 0, len(paths))
	for _, p := range paths {
		out = append(out, Rule{Path: strings.Split(p, "."), Class: class})
	}
	return out
}

func concat(groups ...[]Rule) []Rule {
	var out []Rule
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

func serverFile() FileSpec {
	return FileSpec{
		Path:          "settings.json",
		CreateMissing: true,
		Required: map[string][]string{
			"providerInstances": {"driver"},
			"textGenerators":    {"kind", "baseUrl"},
		},
		Rules: concat(
			rules(ClassPortable,
				// Atomic in T3 (ATOMIC_SETTINGS_KEYS): replaced whole.
				"automaticGitFetchInterval", "backgroundActivity", "defaultModelSelection",
				"fallbackModelSelection", "favorites", "providerHealthRefreshInterval",
				"pullRequestMergeMethod", "reviewGuideModelSelection",
				"sourceControlWriterModelSelection", "speechPostProcessingModelSelection",
				"textGenerationModelSelection", "worktreeCleanup", "worktreeSubmodules",
				// T3 also accepts a legacy string here, so it is one unit.
				"sourceControlWritingStyle",
				// Scalars and lists.
				"agentFeedback", "autoResumeLimitedThreads", "backgroundActivityProfile",
				"branchNameInstructions", "branchNamePrefix", "branchNamingMode",
				"continueThreadsAfterServerUpdate", "defaultAppearance", "defaultAutoPull",
				"defaultTheme", "defaultThreadEnvMode", "enableProviderUpdateChecks",
				"fastWorktreeCheckout", "ghqCloneLayout", "hiddenThreadTags",
				"hideTaggedThreads", "idleCompaction", "keepAwakeWhileAgentsWork",
				"newWorktreesStartFromOrigin", "promptSuggestionsEnabled",
				"removeAgentCreditsOnMerge", "responseStreamingMode", "reviewGuideInstructions",
				"reviewGuidesEnabled", "sidebarAutoSettleAfterDays",
				"sidebarAutoSettleKeepPullRequests", "sidebarAutoSettleOnMerge",
				"snoozeLimitedThreads", "snoozePresets", "speechModelId",
				"speechModelUnloadTimeout", "threadTitleInstructions",
				"usageHistoryRetentionDays", "workflowSkippedRunsKept", "workflowsEnabled",
				// Merged per entry.
				"providerModelPreferences.*", "storageCleanup.*", "usageModelAliases.*",
				"usagePriceOverrides.*",
				"providerInstances.*.driver", "providerInstances.*.displayName",
				"providerInstances.*.accentColor", "providerInstances.*.enabled",
				"providerInstances.*.config.agentId",
				"providerInstances.*.config.autoCompactWindow",
				"providerInstances.*.config.customModels",
				"providerInstances.*.config.distribution",
				"providerInstances.*.config.enabled",
				"providerInstances.*.config.idleCompaction",
				"providerInstances.*.config.registryIconUrl",
				"textGenerators.*.kind", "textGenerators.*.label",
				"textGenerators.*.enabled",
			),
			// A private endpoint is this machine's infrastructure.
			rules(ClassURL, "textGenerators.*.baseUrl"),
			rules(ClassHomePath,
				"providerInstances.*.config.homePath",
				"providerInstances.*.config.shadowHomePath",
			),
			rules(ClassLocal,
				"addProjectBaseDirectory", "defaultAppearanceSetAt", "defaultProjectScripts",
				"defaultThemeSetAt", "deviceHosts", "deviceOnboardingCompleted",
				"disabledSkills", "easDeviceHosts", "environmentIcon", "observability",
				"offeredSourceControlProviders", "previousWorktreesDirectories",
				"projectAgentBrowserAccessOverrides", "projectAutoPullOverrides",
				"projectScriptOverrides", "projectSettingsFolded", "projectSettingsOverrides",
				"simlockDeviceHosts", "simlockDeviceHostsEnabled", "speechAcceleration",
				"speechProjectCustomWords", "usageModelFilter", "worktreesDirectory",
				// Exposure switches: each widens what agents, guests or other
				// machines may reach, so each machine opts in by itself.
				"defaultRuntimeMode", "enableAgentBrowserAccess", "enableAgentDeviceAccess",
				"enableDeviceSupport", "enablePreviewTunnel", "guestSharingEnabled",
				"linkedEnvironmentsEnabled", "requireConnectDeviceApproval",
				"providerInstances.*.usageAccess", "providerInstances.*.config.authMethod",
				"providerInstances.*.config.binaryPath", "providerInstances.*.config.gcpLocation",
				"providerInstances.*.config.gcpProject", "providerInstances.*.config.setupMode",
			),
			rules(ClassSensitive,
				"cloudSpeechCredentials", "mcpServers", "secretProviders", "sourceControlHosts",
				"usageLimitSources", "providerInstances.*.environment",
				"providerInstances.*.config.apiKey", "providerInstances.*.config.launchArgs",
				"textGenerators.*.apiKey",
			),
		),
	}
}

func clientFile() FileSpec {
	return FileSpec{
		Path: "client-settings.json",
		Rules: concat(
			rules(ClassPortable,
				"appearanceContrast", "boringSidebarEnabled", "boringSidebarMultilineRows",
				"browserAutoShowFloatingPreview", "browserDefaultAppearance",
				"browserDefaultViewport", "browserDefaultZoomFactor", "browserLinkTarget",
				"browserRecordingFrameRate", "browserRecordingShowKeyPresses",
				"browserRecordingShowMousePresses", "chatWidth",
				"composerRichTextEnabled", "confirmQuit", "confirmTerminalClose",
				"confirmThreadArchive", "confirmThreadDelete", "confirmThreadUnpin",
				"diffColorScheme", "diffFilesCollapsed", "diffIgnoreWhitespace", "diffLayout",
				"effortDisplay", "environmentIdentificationMode", "favorites",
				"followUpBehavior", "fontFamilyCode", "fontFamilyComposer", "fontFamilySans",
				"fontFamilyTerminal", "fontSizeCode", "fontSizeInterface", "fontSizePrompt",
				"fontSizeTerminal", "fontSmoothing", "glassOpacity", "htmlPreviewWidth",
				"inAppNotificationsEnabled", "language", "loadBalancingEnabled",
				"mathRenderingEnabled", "notificationMode", "panelAnimationDurationMs",
				"persistComposerContextStrip", "proactivePanelsEnabled",
				"providerModelPreferences.*", "pullRequestLinksOpenInApp",
				"screenReaderAnnouncements", "screenReaderWindowTitle", "sendShortcut",
				"showSkillsInSlashMenu", "sideThreadOpenTarget", "sidebarProjectGroupingMode",
				"sidebarProjectSortOrder", "sidebarRowLayout.*", "sidebarThreadSortOrder",
				"sidebarWorkingShelfEnabled", "snapShotAnimations", "snapShotEnabled",
				"snapShotFlash", "snapShotIncludeAccessibility", "snapShotPlaySound",
				"snapShotShortcut", "snapShotSound", "speechCorrectionWord", "speechLanguage",
				"speechPostProcessingPrompt", "speechRemoveFillerWords",
				"speechSilenceFiltering", "speechStreaming", "speechTranslateToEnglish",
				"threadDetailsItems.*", "threadDetailsOrder", "threadDetailsUsageEnabled",
				"timestampFormat", "toolCallVisibility", "voiceShortcutMode", "wordWrap",
			),
			rules(ClassLocal,
				"browserDefaultProfileId", "browserProfiles", "loadBalancingWeights",
				"onboardingCompletedAt", "pullRequestMergeMethodOverrides",
				"sidebarProjectGroupingOverrides", "speechCustomWords", "voiceMicrophone",
				"voiceMicrophones",
			),
			rules(ClassSearchEngine, "browserSearchEngine"),
			// Search URLs can carry a session token (Kagi's private link does).
			rules(ClassSensitive, "browserCustomSearchUrl"),
		),
	}
}
