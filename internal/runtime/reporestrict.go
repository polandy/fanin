package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// errRestricts is a setting an endpoint run would lose although it can restrict a run.
var errRestricts = errors.New("can restrict a run or is unknown to fanin, and a run against an endpoint would lose it; " +
	"remove it or use a worker kind without an endpoint")

// The settings that cannot restrict a run, by the settings reference and schema of claude 2.1.354. Any other key
// refuses the start, also one of a later claude. hooks can restrict: ADR-0019 names them as lost.
const (
	harmlessSettings = " hooks $schema disableAllHooks model advisorModel fallbackModel modelOverrides teammateDefaultModel " +
		"effortLevel alwaysThinkingEnabled fastMode fastModePerSessionOptIn autoCompactEnabled outputStyle language " +
		"apiKeyHelper awsAuthRefresh awsCredentialExport gcpAuthRefresh otelHeadersHelper " +
		"enableAllProjectMcpServers enabledMcpjsonServers extraKnownMarketplaces skippedMarketplaces skippedPlugins " +
		"skipWebFetchPreflight skipDangerousModePermissionPrompt attribution includeCoAuthoredBy includeGitInstructions " +
		"claudeMdExcludes plansDirectory autoMemoryDirectory cleanupPeriodDays fileCheckpointingEnabled worktree " +
		"autoUpdatesChannel minimumVersion defaultShell respectGitignore fileSuggestion statusLine subagentStatusLine " +
		"askUserQuestionTimeout permissionExplainerEnabled respondToBashCommands skillListingBudgetFraction " +
		"skillListingMaxDescChars companyAnnouncements feedbackSurveyRate footerLinksRegexes prUrlTemplate " +
		"showClearContextOnPlanAccept showThinkingSummaries showTurnDuration spinnerTipsEnabled spinnerTipsOverride " +
		"spinnerVerbs syntaxHighlightingDisabled terminalProgressBarEnabled theme tui verbose viewMode voice voiceEnabled " +
		"editorMode vimInsertModeRemaps prefersReducedMotion preferredNotifChannel teammateMode " +
		"agentPushNotifEnabled inputNeededNotifEnabled autoConnectIde autoInstallIdeExtension autoScrollEnabled " +
		"awaySummaryEnabled axScreenReader diffTool disableDeepLinkRegistration emojiCompletionEnabled " +
		"externalEditorContext wheelScrollAccelerationEnabled "
	// harmlessPermissions are the keys of permissions that only widen; deny and ask are carried over.
	harmlessPermissions = " allow additionalDirectories "
	// harmlessModes are the values of permissions.defaultMode that are no stricter than PermissionDefault.
	harmlessModes = ` "default" "acceptEdits" "auto" "bypassPermissions" `
)

// claudeSwitch is a variable that sets claude itself; droppedVar is one the run must not get anyway (MC-21).
var (
	claudeSwitch = regexp.MustCompile(`^(CLAUDE|DISABLE_)`)
	droppedVar   = regexp.MustCompile(`^(` + ownerPrefixes + `|CLAUDE_CODE_OAUTH_TOKEN|CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR)`)
)

// checkRestrictions refuses settings that would restrict claude's own run and are not carried over.
func checkRestrictions(top, perms map[string]json.RawMessage) error {
	var env map[string]json.RawMessage
	if raw, ok := top["env"]; ok {
		if err := json.Unmarshal(raw, &env); err != nil {
			return fmt.Errorf("env has the wrong type: %w", err)
		}
	}
	for _, block := range []struct {
		prefix string
		keys   map[string]json.RawMessage
		passes func(key, value string) bool
	}{
		{"", top, func(k, _ string) bool { return k == "permissions" || k == "env" || listed(harmlessSettings, k) }},
		{"permissions.", perms, func(k, v string) bool {
			return k == "deny" || k == "ask" || listed(harmlessPermissions, k) || k == "defaultMode" && listed(harmlessModes, v)
		}},
		{"env.", env, func(k, _ string) bool { return !claudeSwitch.MatchString(k) || droppedVar.MatchString(k) }},
	} {
		for _, k := range slices.Sorted(maps.Keys(block.keys)) {
			if v := string(block.keys[k]); v != "null" && !block.passes(k, v) {
				return fmt.Errorf("%s%s %w", block.prefix, k, errRestricts)
			}
		}
	}
	return nil
}

// listed reports whether word is one of the blank-separated words of list.
func listed(list, word string) bool { return strings.Contains(list, " "+word+" ") }
