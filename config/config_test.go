package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestGetReleaseCheckCommand(t *testing.T) {
	cfg := Config{
		RepoConfigs: map[string]RepoConfig{
			"owner/repo1": {ReleaseCheckCommand: "release-check"},
		},
	}

	if cmd := cfg.GetReleaseCheckCommand("owner/repo1"); cmd != "release-check" {
		t.Errorf("expected 'release-check', got %q", cmd)
	}
	if cmd := cfg.GetReleaseCheckCommand("owner/repo2"); cmd != "" {
		t.Errorf("expected empty string for unconfigured repo, got %q", cmd)
	}
}

func TestInitialize_DuplicatePlugins(t *testing.T) {
	// Use a temporary directory for XDG_CONFIG_HOME to avoid touching real config
	tempDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempDir)

	// Mock UserHomeDir to avoid accessing real home directory during migration check
	oldUserHomeDir := UserHomeDir
	defer func() { UserHomeDir = oldUserHomeDir }()
	UserHomeDir = func() (string, error) {
		return tempDir, nil
	}

	configPath := filepath.Join(tempDir, "codereviewserver.toml")

	content := `
[[Plugins]]
Name = "test-plugin"
Command = "echo 1"

[[Plugins]]
Name = "test-plugin"
Command = "echo 2"
`
	err := os.WriteFile(configPath, []byte(content), 0644)
	if err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	err = Initialize()
	if err == nil {
		t.Errorf("expected error for duplicate plugin names, got nil")
	} else if err.Error() != "duplicate plugin name found: test-plugin" {
		t.Errorf("expected 'duplicate plugin name found: test-plugin', got '%v'", err)
	}
}

func TestInitialize_UniquePlugins(t *testing.T) {
	// Use a temporary directory for XDG_CONFIG_HOME to avoid touching real config
	tempDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempDir)

	// Mock UserHomeDir to avoid accessing real home directory during migration check
	oldUserHomeDir := UserHomeDir
	defer func() { UserHomeDir = oldUserHomeDir }()
	UserHomeDir = func() (string, error) {
		return tempDir, nil
	}

	configPath := filepath.Join(tempDir, "codereviewserver.toml")

	content := `
[[Plugins]]
Name = "plugin-1"
Command = "echo 1"

[[Plugins]]
Name = "plugin-2"
Command = "echo 2"
`
	err := os.WriteFile(configPath, []byte(content), 0644)
	if err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	err = Initialize()
	if err != nil {
		t.Errorf("expected no error for unique plugin names, got %v", err)
	}

	// Verify DB was created in the correct location (subdir of HOME/.crs)
	dbPath := filepath.Join(tempDir, ".crs", "codereviewserver.db")
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		t.Errorf("expected database to be created at %s, but it was not found", dbPath)
	}
}

func TestParseConfig(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    *Config
		wantErr bool
	}{
		{
			name: "Basic Config",
			content: `
GithubUsername = "user"
Repos = ["owner/repo"]
`,
			want: &Config{
				GithubUsername: "user",
				Repos:          []string{"owner/repo"},
				RepoLocation:   "~/",
				SleepDuration:  10 * time.Minute,
			},
			wantErr: false,
		},
		{
			name: "Section Priority",
			content: `
[SectionPriority]
"High Priority" = 10
"Low Priority" = 100
`,
			want: &Config{
				RepoLocation:  "~/",
				SleepDuration: 10 * time.Minute,
				SectionPriority: map[string]int{
					"High Priority": 10,
					"Low Priority":  100,
				},
			},
			wantErr: false,
		},
		{
			name: "Section Sorting",
			content: `
[SectionSorting]
"My PRs" = "newest_first"
"Team PRs" = "oldest_first"
`,
			want: &Config{
				RepoLocation:  "~/",
				SleepDuration: 10 * time.Minute,
				SectionSorting: map[string]string{
					"My PRs":   "newest_first",
					"Team PRs": "oldest_first",
				},
			},
			wantErr: false,
		},
		{
			name: "Custom Sleep and Repo Location",
			content: `
RepoLocation = "/custom/path"
SleepDuration = 5
`,
			want: &Config{
				RepoLocation:  "/custom/path",
				SleepDuration: 5 * time.Minute,
			},
			wantErr: false,
		},
		{
			name: "RepoConfigs with release check",
			content: `
Repos = ["owner/repo1", "owner/repo2"]

[RepoConfigs."owner/repo1"]
ReleaseCheckCommand = "release-check"

[RepoConfigs."owner/repo2"]
ReleaseCheckCommand = "/usr/bin/my-release-checker"
`,
			want: &Config{
				Repos:         []string{"owner/repo1", "owner/repo2"},
				RepoLocation:  "~/",
				SleepDuration: 10 * time.Minute,
				RepoConfigs: map[string]RepoConfig{
					"owner/repo1": {ReleaseCheckCommand: "release-check"},
					"owner/repo2": {ReleaseCheckCommand: "/usr/bin/my-release-checker"},
				},
			},
			wantErr: false,
		},
		{
			name: "Duplicate Plugins",
			content: `
[[Plugins]]
Name = "dup"
Command = "echo 1"

[[Plugins]]
Name = "dup"
Command = "echo 2"
`,
			want:    nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseConfig([]byte(tt.content))
			if (err != nil) != tt.wantErr {
				t.Errorf("parseConfig() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr {
				if got.GithubUsername != tt.want.GithubUsername {
					t.Errorf("GithubUsername = %v, want %v", got.GithubUsername, tt.want.GithubUsername)
				}
				if got.RepoLocation != tt.want.RepoLocation {
					t.Errorf("RepoLocation = %v, want %v", got.RepoLocation, tt.want.RepoLocation)
				}
				if got.SleepDuration != tt.want.SleepDuration {
					t.Errorf("SleepDuration = %v, want %v", got.SleepDuration, tt.want.SleepDuration)
				}
				if len(got.Repos) != len(tt.want.Repos) {
					t.Errorf("Repos length = %v, want %v", len(got.Repos), len(tt.want.Repos))
				}
				if len(got.SectionPriority) != len(tt.want.SectionPriority) {
					t.Errorf("SectionPriority length = %v, want %v", len(got.SectionPriority), len(tt.want.SectionPriority))
				}
				for k, v := range tt.want.SectionPriority {
					if got.SectionPriority[k] != v {
						t.Errorf("SectionPriority[%s] = %v, want %v", k, got.SectionPriority[k], v)
					}
				}
				if len(got.SectionSorting) != len(tt.want.SectionSorting) {
					t.Errorf("SectionSorting length = %v, want %v", len(got.SectionSorting), len(tt.want.SectionSorting))
				}
				for k, v := range tt.want.SectionSorting {
					if got.SectionSorting[k] != v {
						t.Errorf("SectionSorting[%s] = %v, want %v", k, got.SectionSorting[k], v)
					}
				}
				if len(got.RepoConfigs) != len(tt.want.RepoConfigs) {
					t.Errorf("RepoConfigs length = %v, want %v", len(got.RepoConfigs), len(tt.want.RepoConfigs))
				}
				for k, v := range tt.want.RepoConfigs {
					if got.RepoConfigs[k].ReleaseCheckCommand != v.ReleaseCheckCommand {
						t.Errorf("RepoConfigs[%s].ReleaseCheckCommand = %v, want %v", k, got.RepoConfigs[k].ReleaseCheckCommand, v.ReleaseCheckCommand)
					}
				}
			}
		})
	}
}

// A ProjectListWorkflow written with the single-epic JiraEpic reads as the
// JiraEpics list, so nothing past parsing has two forms to handle.
func TestParseConfigFoldsJiraEpicIntoJiraEpics(t *testing.T) {
	cfg, err := parseConfig([]byte(`
[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "legacy"
SectionTitle = "Legacy"
JiraEpic = " BOARD-1 "

[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "both"
SectionTitle = "Both"
JiraEpic = "BOARD-3"
JiraEpics = ["BOARD-2", "board-3"]

[[Workflows]]
WorkflowType = "ProjectListWorkflow"
Name = "list"
SectionTitle = "List"
JiraEpics = ["BOARD-4", "BOARD-5"]
`))
	if err != nil {
		t.Fatalf("parseConfig() error = %v", err)
	}
	want := [][]string{
		{"BOARD-1"},
		{"BOARD-2", "board-3"}, // already listed, in another case
		{"BOARD-4", "BOARD-5"},
	}
	for i, wf := range cfg.RawWorkflows {
		if !slices.Equal(wf.JiraEpics, want[i]) {
			t.Errorf("workflow %q: JiraEpics = %q, want %q", wf.Name, wf.JiraEpics, want[i])
		}
		if wf.JiraEpic != "" {
			t.Errorf("workflow %q: JiraEpic = %q, want it folded into JiraEpics", wf.Name, wf.JiraEpic)
		}
	}
}

func TestParseConfigReadsGitHubAPIRoutes(t *testing.T) {
	got, err := parseConfig([]byte(`
[GitHubAPI]
Reactions = "graphql"
Mergeability = "rest"
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	want := GitHubAPISettings{Reactions: GitHubAPIGraphQL, Mergeability: GitHubAPIREST}
	if got.GitHubAPI != want {
		t.Errorf("GitHubAPI = %+v, want %+v", got.GitHubAPI, want)
	}
	if routes := got.GitHubAPI.Routes(); routes["ReviewRequestHistory"] != "" {
		t.Errorf("ReviewRequestHistory = %q, want unset", routes["ReviewRequestHistory"])
	}
}

func TestSectionPluginsCollectsEachSectionsAlwaysRunPlugins(t *testing.T) {
	got, err := parseConfig([]byte(`
[[Plugins]]
Name = "Style"
Command = "style_guidelines"
OnlyOnDemand = true

[[Plugins]]
Name = "Security"
Command = "security_check"
OnlyOnDemand = true

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Team PRs"
SectionTitle = "Team"
AlwaysRunPlugins = ["Style"]

[[Workflows]]
WorkflowType = "WaitingOnMeWorkflow"
Name = "Team PRs waiting on me"
SectionTitle = "Team"
AlwaysRunPlugins = ["Security", "Style"]

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Mine"
SectionTitle = "My PRs"
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if want := []string{"Style"}; !slices.Equal(got.RawWorkflows[0].AlwaysRunPlugins, want) {
		t.Errorf("AlwaysRunPlugins = %v, want %v", got.RawWorkflows[0].AlwaysRunPlugins, want)
	}
	// Workflows writing into one section pool their plugins; a section that
	// names none is left out.
	want := map[string][]string{"Team": {"Style", "Security"}}
	if sections := got.SectionPlugins(); !maps.EqualFunc(sections, want, slices.Equal) {
		t.Errorf("SectionPlugins() = %v, want %v", sections, want)
	}
	if problems := Validate(got); len(problems) != 0 {
		t.Errorf("expected no problems, got %v", problems)
	}
}

func TestSectionRankPromptsNamesEachRankedSection(t *testing.T) {
	got, err := parseConfig([]byte(`
[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Team PRs"
SectionTitle = "Team"
RankPrompt = """
Anything blocking a release first.
Then the smallest."""

[[Workflows]]
WorkflowType = "WaitingOnMeWorkflow"
Name = "Team PRs waiting on me"
SectionTitle = "Team"

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Mine"
SectionTitle = "My PRs"
RankPrompt = "   "
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	// One workflow's prompt ranks the section all of them write into; a
	// blank one ranks nothing.
	want := map[string]string{"Team": "Anything blocking a release first.\nThen the smallest."}
	if prompts := got.SectionRankPrompts(); !maps.Equal(prompts, want) {
		t.Errorf("SectionRankPrompts() = %q, want %q", prompts, want)
	}
	if problems := Validate(got); len(problems) != 0 {
		t.Errorf("expected no problems, got %v", problems)
	}
}

func TestSectionAutoApproveMergesEachSectionsSettings(t *testing.T) {
	got, err := parseConfig([]byte(`
[[Plugins]]
Name = "Style"
Command = "style_guidelines"
OnlyOnDemand = true

[[Plugins]]
Name = "Security"
Command = "security_check"

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Team PRs"
SectionTitle = "Team"
AlwaysRunPlugins = ["Style"]
AutoApprove = true
AutoApprovePlugins = ["Security"]
AutoApprovePrompt = "Docs changes are fine."

[[Workflows]]
WorkflowType = "WaitingOnMeWorkflow"
Name = "Team PRs waiting on me"
SectionTitle = "Team"
AutoApprove = true
AutoApprovePlugins = ["Style", "Security"]
AutoApprovePrompt = "Nothing touching auth."

[[Workflows]]
WorkflowType = "SyncReviewRequestsWorkflow"
Name = "Mine"
SectionTitle = "My PRs"
AutoApprovePlugins = ["Security"]
AutoApprovePrompt = "Switched off, so ignored."
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if problems := Validate(got); len(problems) != 0 {
		t.Fatalf("expected no problems, got %v", problems)
	}

	// The workflows writing into a section pool their checks and prompts; one
	// that doesn't turn AutoApprove on adds nothing.
	sections := got.SectionAutoApprove()
	team, ok := sections["Team"]
	if len(sections) != 1 || !ok {
		t.Fatalf("SectionAutoApprove() = %+v", sections)
	}
	if !slices.Equal(team.Plugins, []string{"Security", "Style"}) ||
		!slices.Equal(team.Prompts, []string{"Docs changes are fine.", "Nothing touching auth."}) ||
		!slices.Equal(team.Sections, []string{"Team"}) {
		t.Errorf("Team = %+v", team)
	}
	// Its checks run on every PR there, like AlwaysRunPlugins; a switched-off
	// section's don't.
	if want := map[string][]string{"Team": {"Style", "Security"}}; !maps.EqualFunc(got.SectionPlugins(), want, slices.Equal) {
		t.Errorf("SectionPlugins() = %v, want %v", got.SectionPlugins(), want)
	}

	// A PR's settings are its sections' merged; none, and it's off.
	if s, ok := got.AutoApproveFor([]string{"My PRs", "Team"}); !ok || !slices.Equal(s.Sections, []string{"Team"}) {
		t.Errorf("AutoApproveFor = %+v, %v", s, ok)
	}
	if _, ok := got.AutoApproveFor([]string{"My PRs"}); ok {
		t.Error("My PRs doesn't turn auto-approve on")
	}
}

func TestAutoApproveIsSwitchedOnBySections(t *testing.T) {
	cfg, err := parseConfig([]byte(`
[[AIFeatures]]
ID = "auto-approve"
Provider = "openrouter"
Model = "openai/gpt-5"
Automatic = true
`))
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	// No section turns it on: the entry alone enables nothing.
	if entry, _ := cfg.AIFeatureSettings(AutoApproveFeatureID); entry.Enabled || entry.Automatic || entry.Provider != "openrouter" {
		t.Errorf("entry = %+v", entry)
	}
	if problems := Validate(cfg); len(problems) != 0 {
		t.Errorf("a switched-off feature's settings aren't checked: %v", problems)
	}

	cfg.RawWorkflows = []RawWorkflow{{WorkflowType: "SyncReviewRequestsWorkflow", Name: "w", SectionTitle: "S", AutoApprove: true}}
	entry, ok := cfg.AIFeatureSettings(AutoApproveFeatureID)
	if !ok || !entry.Enabled || entry.Automatic || entry.Provider != "openrouter" || entry.Model != "openai/gpt-5" {
		t.Errorf("entry = %+v, %v", entry, ok)
	}
	// It runs per section, never on every PR.
	if slices.Contains(cfg.AutomaticAIFeatures(), AutoApproveFeatureID) {
		t.Errorf("AutomaticAIFeatures() = %v", cfg.AutomaticAIFeatures())
	}

	// Without an entry, the [AI] defaults pick its provider.
	cfg.AIFeatures = nil
	if entry, ok := cfg.AIFeatureSettings(AutoApproveFeatureID); !ok || !entry.Enabled || entry.ID != AutoApproveFeatureID {
		t.Errorf("entry = %+v, %v", entry, ok)
	}

	// Once on, its provider is checked like any enabled feature's.
	cfg.AIFeatures = []AIFeature{{ID: AutoApproveFeatureID, Provider: "openrouter"}}
	if problems := Validate(cfg); len(problems) != 1 || problems[0].Field != "AIFeatures[0].Model" {
		t.Errorf("problems = %v", problems)
	}
}

// A PR in two auto-approve sections gets their checks and prompts in file
// order, whatever order its sections are listed in (the DB lists them by
// name), so its settings — and the digest its verdict is keyed by — don't
// depend on what a section is called.
func TestAutoApproveForMergesInFileOrder(t *testing.T) {
	cfg := Config{RawWorkflows: []RawWorkflow{
		{WorkflowType: "SyncReviewRequestsWorkflow", Name: "First", SectionTitle: "Zeta",
			AutoApprove: true, AutoApprovePlugins: []string{"a"}, AutoApprovePrompt: "first"},
		{WorkflowType: "SyncReviewRequestsWorkflow", Name: "Off", SectionTitle: "Beta",
			AutoApprovePlugins: []string{"ignored"}},
		{WorkflowType: "SyncReviewRequestsWorkflow", Name: "Second", SectionTitle: "Alpha",
			AutoApprove: true, AutoApprovePlugins: []string{"b", "a"}, AutoApprovePrompt: "second"},
	}}
	for _, sections := range [][]string{{"Alpha", "Beta", "Zeta"}, {"Zeta", "Alpha"}} {
		got, ok := cfg.AutoApproveFor(sections)
		if !ok || !slices.Equal(got.Sections, []string{"Zeta", "Alpha"}) ||
			!slices.Equal(got.Plugins, []string{"a", "b"}) ||
			!slices.Equal(got.Prompts, []string{"first", "second"}) {
			t.Errorf("AutoApproveFor(%v) = %+v, %v", sections, got, ok)
		}
	}
}
