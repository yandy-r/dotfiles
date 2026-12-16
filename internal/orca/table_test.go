package orca

import (
	"path"
	"testing"
)

// TestDefaultDomains_Golden locks the classification of a representative key
// set. A change here is a change to what leaves the machine: review it as such.
func TestDefaultDomains_Golden(t *testing.T) {
	settings, ui := settingsDomain(), uiDomain()
	cases := []struct {
		d    Domain
		key  string
		want Class
	}{
		// settings: secrets and accounts never sync.
		{settings, "opencodeSessionCookie", ClassSecret},
		{settings, "opencodeGoApiKey", ClassSecret},
		{settings, "claudeManagedAccounts", ClassSecret},
		{settings, "codexManagedAccounts", ClassSecret},
		{settings, "activeClaudeManagedAccountIdsByRuntime", ClassSecret},
		{settings, "agentDefaultEnv", ClassSecret},
		{settings, "agentCmdOverrides", ClassSecret},
		{settings, "nativeChatShellEnvironmentVariables", ClassSecret},
		{settings, "httpProxyUrl", ClassSecret},
		{settings, "telemetry.installId", ClassSecret},
		{settings, "telemetry.optedIn", ClassSecret},
		{settings, "voice.openAiApiKeyConfigured", ClassSecret},
		{settings, "someFutureAuthToken", ClassSecret},
		{settings, "newProviderApiKey", ClassSecret},
		{settings, "browserKagiSessionLink", ClassSecret},
		// settings: machine-local state and migration markers.
		{settings, "machineName", ClassLocal},
		{settings, "workspaceDirHistory", ClassLocal},
		{settings, "floatingTerminalTrustedCwds", ClassLocal},
		{settings, "voice.microphoneDeviceId", ClassLocal},
		{settings, "voice.modelsDir", ClassLocal},
		{settings, "notifications.customSoundPath", ClassLocal},
		{settings, "terminalWindowsShell", ClassLocal},
		{settings, "terminalWindowsWslDistro", ClassLocal},
		{settings, "commitMessageAi.discoveredModelsByAgent", ClassLocal},
		{settings, "sourceControlAi.selectedModelByAgentByHost", ClassLocal},
		{settings, "pluginConsents", ClassLocal},
		{settings, "agentYoloDefaultsMigrated", ClassLocal},
		{settings, "floatingTerminalCwdMigratedToAppWorkspace", ClassLocal},
		{settings, "autoRenameBranchFromWorkDefaultedOn", ClassLocal},
		{settings, "uiLanguagePortugueseMigrationApplied", ClassLocal},
		{settings, "tabSwitchKeybindingSeed", ClassLocal},
		{settings, "terminalDefaultShell", ClassLocal},
		{settings, "workspaceCleanupPolicy", ClassLocal},
		{settings, "openInApplications", ClassLocal},
		{settings, "terminalQuickCommands", ClassLocal},
		{settings, "sourceControlAi.customAgentCommand", ClassLocal},
		{settings, "commitMessageAi.customPrompt", ClassLocal},
		{settings, "antigravityAccountEmail", ClassSecret},
		{settings, "browserProxyAuthHeader", ClassSecret},
		// settings: paths.
		{settings, "workspaceDir", ClassPath},
		{settings, "floatingTerminalCwd", ClassPath},
		// settings: portable preferences.
		{settings, "theme", ClassSync},
		{settings, "terminalFontSize", ClassSync},
		{settings, "terminalCustomThemes", ClassSync},
		{settings, "editorFormatOnSave", ClassSync},
		{settings, "notifications.enabled", ClassSync},
		{settings, "voice.dictationLanguage", ClassSync},
		{settings, "sourceControlAi.prCreationDefaults", ClassSync},
		{settings, "commitMessageAi.enabled", ClassSync},
		{settings, "experimentalPet", ClassSync},
		{settings, "skipDeleteWorktreeConfirm", ClassSync},
		{settings, "floatingTerminalEnabled", ClassSync},
		{settings, "neverSeenBefore", ClassUnmanaged},
		// Orca 1.4.311: account lists, host state and rollout flags stay local.
		{settings, "pausedAccounts", ClassSecret},
		{settings, "providerAccountOrder", ClassSecret},
		{settings, "defaultWorktreeHostId", ClassLocal},
		{settings, "giteaApiBaseUrl", ClassLocal},
		{settings, "wslDriveLegacyGitRepoIds", ClassLocal},
		{settings, "floatingWorkspaceInSettings", ClassLocal},
		{settings, "worktreeCardStyleInSettings", ClassLocal},
		{settings, "workspaceBoardAvailable", ClassLocal},
		{settings, "orcaChatHistoryNoticeEligible", ClassLocal},
		{settings, "agentBrowserUseEnabled", ClassSync},
		{settings, "aiVaultSearch", ClassSync},
		{settings, "deleteChatHistoryWithWorkspace", ClassSync},
		{settings, "deleteOrcaChatsWithWorkspace", ClassSync},
		{settings, "deleteAgentTranscriptsWithWorkspace", ClassSync},
		// ui.
		{ui, "trustedOrcaHooks", ClassSecret},
		{ui, "windowBounds", ClassLocal},
		{ui, "_sortBySmartMigrated", ClassLocal},
		{ui, "lastActiveRepoId", ClassLocal},
		{ui, "explorerDisplayRootByWorktree", ClassLocal},
		{ui, "acknowledgedAgentsByPaneKey", ClassLocal},
		{ui, "agentsVisibleHostIds", ClassLocal},
		{ui, "pluginsAlphaNoticeDismissed", ClassLocal},
		{ui, "trayMinimizeNoticeShown", ClassLocal},
		{ui, "sidebarWidth", ClassSync},
		{ui, "agentsGroupBy", ClassSync},
		{ui, "statusBarItems", ClassSync},
		{ui, "hideSleepingWorkspaces", ClassSync},
		{ui, "uiZoomLevel", ClassSync},
		{ui, "activityMarkSeeds", ClassLocal},
		{ui, "botsVisibleHostIds", ClassLocal},
		{ui, "usageMachine", ClassLocal},
		{ui, "worktreeCardsMinimalDisplayIntroSeen", ClassLocal},
		{ui, "activityInboxStatusFilter", ClassSync},
	}
	for _, c := range cases {
		if got := c.d.Classify(c.key); got != c.want {
			t.Errorf("%s %q = %s, want %s", c.d.Name, c.key, got, c.want)
		}
	}
}

func TestDefaultDomains_PatternsValid(t *testing.T) {
	for _, d := range DefaultDomains() {
		for _, r := range d.Rules {
			if _, err := path.Match(r.Pattern, ""); err != nil {
				t.Errorf("%s: bad pattern %q: %v", d.Name, r.Pattern, err)
			}
		}
	}
}

// Keys that let an agent use the browser or delete history are called out
// before apply writes them.
func TestDefaultDomains_ReviewKeys(t *testing.T) {
	for _, key := range []string{
		"agentBrowserUseEnabled", "deleteChatHistoryWithWorkspace",
		"deleteOrcaChatsWithWorkspace", "deleteAgentTranscriptsWithWorkspace",
	} {
		if !settingsDomain().NeedsReview(key) {
			t.Errorf("%s is not flagged for review", key)
		}
	}
}
