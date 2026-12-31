package server

import (
	"context"
	"crs/config"
	"crs/database"
	"crs/subprocess"
	"crs/workflows"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// pluginTimeout is how long one run of a plugin may take. The bundled reviews are
// conversations of several dozen model calls, and need most of it when their
// provider is busy (reviewkit's runTimeout). A job that takes longer is for a
// plugin that answers and is polled (plugin_polling.go).
const pluginTimeout = 10 * time.Minute

// lostPendingAfter is how old a "pending" plugin row has to be before its run
// counts as lost: the plugin timeout, with a minute more to store the result.
// A run that old was cut off with its process (a server restarted or killed
// mid-run), and nothing else would ever replace its row. A variable so tests
// can shorten it.
var lostPendingAfter = pluginTimeout + time.Minute

// Plugin result statuses the runner writes itself; a run's own outcome is
// "success" or "error", and "deferred" is MarkPluginDeferred's placeholder.
const (
	// pluginStatusPending is a run in progress: its process running, or an
	// intermediate response the server is polling the plugin about.
	pluginStatusPending = "pending"
	pluginStatusSuccess = "success"
	pluginStatusError   = "error"
)

// pendingRunLost reports whether a stored row is a "pending" one whose run
// can't still be going (see lostPendingAfter). Such a row settles nothing: the
// plugin counts as not run at its SHA. An intermediate response is never
// lost this way: no process is running for it between polls, however long the
// job takes, and a server that starts up or runs the PR's plugins picks its
// polling up again (see plugin_polling.go).
func pendingRunLost(row database.PluginResultRow) bool {
	return row.Status == pluginStatusPending && !row.UpdatedAt.IsZero() && time.Since(row.UpdatedAt) > lostPendingAfter &&
		!polledResult(row)
}

// maxAutomaticPluginProcs caps how many automatic plugin runs execute at once.
// Automatic runs are fan-out work: opening the dashboard warms every visible
// PR, so without a cap one page load can launch dozens of plugin processes,
// each competing for CPU and for the server's single SQLite connection with
// the request the reviewer is actually waiting on. Explicit runs (a rerun, or
// an on-demand plugin someone asked for by name) are never queued behind this
// - someone is watching those. A plugin a section always runs is fan-out work
// too, so its unforced runs queue here like automatic ones.
const maxAutomaticPluginProcs = 4

var automaticPluginSlots = make(chan struct{}, maxAutomaticPluginProcs)

// queuedPluginRuns holds the unforced runs claimed and not finished yet, keyed
// by PR, plugin, head SHA and call type. Such a run writes "pending" only once
// it has a slot, so without this a second dispatch for the same head - the
// workflow writing the PR into a section while its post-update hooks run -
// would find nothing stored and start the plugin again. The call type is in
// the key because a section's explicit run isn't the automatic one the PR got
// before joining it (see runSettled).
var queuedPluginRuns sync.Map

// PluginCallType describes why a plugin is being executed. It is handed to the
// plugin binary via the --call-type flag so a plugin can adapt its behaviour to
// the situation - for instance skipping cached work on an automatic run but
// redoing it from scratch when a reviewer asked for a rerun.
type PluginCallType string

const (
	// PluginCallAutomatic is a run the server triggered on its own, when a PR
	// was fetched or its head SHA changed.
	PluginCallAutomatic PluginCallType = "automatic"
	// PluginCallExplicit is a run of a deferred (OnlyOnDemand) plugin, which
	// only ever executes because someone asked for it by name, or a run of any
	// plugin because the PR is in a section that always runs it as though
	// someone had (AlwaysRunPlugins).
	PluginCallExplicit PluginCallType = "explicit"
	// PluginCallRerun is a requested rerun of a plugin that would otherwise
	// have run automatically.
	PluginCallRerun PluginCallType = "rerun"
	// PluginCallPoll is a poll of a plugin whose run answered with an
	// intermediate response (see plugin_polling.go), passed with the response's
	// poll token in --poll-token. It is never stored: the result keeps the
	// call type of the run the poll continues.
	PluginCallPoll PluginCallType = "poll"
)

// callTypeFor maps a plugin and the way RunPluginsForce was invoked onto the
// call type reported to the plugin. A deferred plugin never runs
// automatically - it runs because someone asked for it, or because its PR's
// section always runs it as though someone had - so every run of one is an
// explicit request for it. section says the PR is in a section that always
// runs the plugin: there the run a plugin would otherwise make automatically
// is an explicit one too, while a rerun someone asked for stays a rerun.
func callTypeFor(plugin config.Plugin, force, section bool) PluginCallType {
	switch {
	case plugin.OnlyOnDemand, section && !force:
		return PluginCallExplicit
	case force:
		return PluginCallRerun
	default:
		return PluginCallAutomatic
	}
}

// RunPlugins executes all configured plugins for a given PR.
// It is intended to run asynchronously.
// Plugins are only executed if the current SHA differs from the SHA for which they were last run.
func RunPlugins(owner, repo string, number int, sha string, diff string, commentsJSON string, metadataJSON string, branch string) {
	RunPluginsForce(owner, repo, number, sha, diff, commentsJSON, metadataJSON, branch, false, nil)
}

// RunPluginsForce executes plugins with optional force rerun and specific plugin selection.
// force=true bypasses the SHA check and reruns plugins even if SHA hasn't changed.
// plugins=nil or empty means run all configured plugins, apart from the deferred
// ones the PR's sections don't always run; otherwise run only the specified ones.
// A plugin the PR's sections always run gets an explicit run in place of an
// automatic one (callTypeFor).
func RunPluginsForce(owner, repo string, number int, sha string, diff string, commentsJSON string, metadataJSON string, branch string, force bool, plugins []string) {
	var wg sync.WaitGroup
	pluginMap := make(map[string]bool)
	if len(plugins) > 0 {
		for _, p := range plugins {
			pluginMap[p] = true
		}
	}
	// The plugins the PR's sections always run: the deferred ones among them
	// run with the rest when nobody named which plugins to run, and none of
	// them runs automatically.
	sectionRuns := sectionPlugins(owner, repo, number)
	// A plugin some section always runs would run automatically here only to
	// run again, explicitly, once the cycle running these hooks writes the PR
	// into that section: a PR in several sections, or new to one, would pay
	// for the plugin twice at one head. So such a run waits for the sections
	// to be written and then takes the call type they give it; the section's
	// own run and this one are then one run (executePlugin's queue key and
	// runSettled). Only those runs wait: the rest start at once.
	waits := awaitsSections(sectionRuns)
	sectionRunsAfterWrites := sync.OnceValue(func() map[string]bool {
		awaitSectionWrites()
		return sectionPlugins(owner, repo, number)
	})

	for _, plugin := range config.C().Plugins {
		// If specific plugins requested, skip if not in the list
		if len(pluginMap) > 0 && !pluginMap[plugin.Name] {
			continue
		}
		// Skip on-demand plugins unless explicitly requested by name, or
		// always run by a section the PR is in
		if plugin.OnlyOnDemand && !pluginMap[plugin.Name] && !sectionRuns[plugin.Name] {
			markPluginDeferred(owner, repo, number, plugin.Name, sha)
			continue
		}
		wg.Add(1)
		go func(p config.Plugin) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					slog.Error("Plugin runner panicked", "plugin", p.Name, "panic", r)
				}
			}()
			inSection := sectionRuns[p.Name]
			if !force && waits(p) {
				inSection = sectionRunsAfterWrites()[p.Name]
			}
			executePlugin(p, owner, repo, number, sha, diff, commentsJSON, metadataJSON, branch, callTypeFor(p, force, inSection), force)
		}(plugin)
	}

	wg.Wait()
}

// sectionWritesWait bounds how long a plugin run waits for a cycle to write
// its sections. A cycle usually writes them well within it; one that takes
// longer, or is stuck, mustn't hold the run - a reviewer may have opened the
// PR - which goes ahead as though the PR's sections were final, at worst
// running again for a section the cycle then writes the PR into.
const sectionWritesWait = 2 * time.Minute

// awaitSectionWrites waits for a running cycle to write its sections, for
// at most sectionWritesWait (workflows.WaitForSectionWrites). A variable so
// tests can stand in for the cycle.
var awaitSectionWrites = func() {
	if !workflows.WaitForSectionWrites(sectionWritesWait) {
		slog.Warn("Gave up waiting for the cycle to write its sections; running plugins as the PR's sections stand", "after", sectionWritesWait)
	}
}

// awaitsSections returns whether an unforced run of a plugin waits for the
// sections to be written: it would run automatically although some section
// always runs it, the PR not being in such a section (sectionRuns) yet.
// Deferred plugins never run automatically, so only one that runs on its own
// waits.
func awaitsSections(sectionRuns map[string]bool) func(config.Plugin) bool {
	elsewhere := map[string]bool{}
	for _, names := range config.C().SectionPlugins() {
		for _, name := range names {
			elsewhere[name] = true
		}
	}
	return func(plugin config.Plugin) bool {
		return !plugin.OnlyOnDemand && !sectionRuns[plugin.Name] && elsewhere[plugin.Name]
	}
}

// markPluginDeferred records a "deferred" status so clients know a plugin
// exists but hasn't been requested yet - unless a result for this head is
// already stored, such as a run someone asked for, which is kept.
func markPluginDeferred(owner, repo string, number int, plugin, sha string) {
	written, err := config.C().DB.MarkPluginDeferred(owner, repo, number, plugin, sha)
	if err != nil {
		slog.Error("Failed to record deferred plugin status", "plugin", plugin, "error", err)
		return
	}
	if written {
		notifyPluginOutputChanged(owner, repo, number, plugin, "deferred")
	}
}

// sectionPlugins returns the plugins the sections holding a PR always run (a
// workflow's AlwaysRunPlugins), as a set. It is nil without reading
// the DB when no section names any.
func sectionPlugins(owner, repo string, number int) map[string]bool {
	cfg := config.C()
	bySection := cfg.SectionPlugins()
	if len(bySection) == 0 || cfg.DB == nil {
		return nil
	}
	// The identifier the workflows give a PR's item: its base repo's full
	// name and its number.
	sections, err := cfg.DB.SectionsHoldingItem(fmt.Sprintf("%s/%s-%d", owner, repo, number))
	if err != nil {
		slog.Error("Failed to look up the sections holding a PR", "repo", repo, "pr", number, "error", err)
		return nil
	}
	plugins := map[string]bool{}
	for _, section := range sections {
		for _, name := range bySection[section] {
			plugins[name] = true
		}
	}
	return plugins
}

// RunSectionPlugins runs the plugins the sections holding a PR always run,
// each that hasn't had an explicit run at the PR's head yet, as RunPlugins
// would run them with the rest. The workflow layer calls it as it writes a PR
// into such a section (see workflows.SetSectionPluginsHook): a PR's
// post-update hooks run before a cycle has written its sections, so a PR the
// cycle is adding isn't in one yet when they look - and a plugin that isn't
// deferred has had its automatic run by then, which the explicit one replaces.
// Inputs come from the DB caches, the same ones a manual run reads; it blocks
// while the plugins run, so callers run it in a goroutine.
//
// It then looks at the PR's auto-approve decision (checkAutoApprove), which a
// PR joining a section that turns it on may already have everything for.
func RunSectionPlugins(owner, repo string, number int) {
	defer checkAutoApprove(owner, repo, number)
	always := sectionPlugins(owner, repo, number)
	if len(always) == 0 {
		return
	}
	db := config.C().DB
	head, _, _ := db.GetPullRequestSHAs(number, repo)
	var due []string
	for _, plugin := range config.C().Plugins {
		if !always[plugin.Name] {
			continue
		}
		// A settled run is still due when its result is an intermediate
		// response nothing here is polling: executePlugin takes the polling up.
		if head == "" || !runSettled(owner, repo, number, plugin.Name, head, PluginCallExplicit) ||
			orphanedPoll(owner, repo, number, plugin.Name, head) {
			due = append(due, plugin.Name)
		}
	}
	if len(due) == 0 {
		return
	}

	inputs, sha, err := pluginInputsFromCaches(owner, repo, number)
	if err != nil {
		slog.Error("Error fetching PR details for section plugins", "repo", repo, "pr", number, "error", err)
		return
	}
	slog.Info("Running the plugins the PR's sections always run", "repo", repo, "pr", number, "plugins", due)
	RunPluginsForce(owner, repo, number, sha, inputs.diff, inputs.comments, inputs.metadata, inputs.branch, false, due)
}

// pluginInputs is what a plugin can be handed about a PR besides which PR it
// is, each passed only when the plugin's config includes it (pluginArgs).
type pluginInputs struct {
	diff     string // --diff
	comments string // --comments: the PR's comments as JSON
	metadata string // --headers: pluginMetadataJSON
	branch   string // --branch: the head branch
}

// pluginInputsFromCaches gathers a PR's plugin inputs from the DB caches, the
// way a rerun reads them, with the head SHA they are for.
func pluginInputsFromCaches(owner, repo string, number int) (pluginInputs, string, error) {
	db := config.C().DB
	details, err := GetPRDetails(owner, repo, number, false)
	if err != nil {
		return pluginInputs{}, "", err
	}
	inputs := pluginInputs{comments: "[]", metadata: "{}", diff: details.Diff, branch: details.Metadata.HeadRef}
	if rawComments, _ := db.GetPRComments(number, repo); rawComments != "" {
		inputs.comments = rawComments
	}
	if metadataJSON, err := pluginMetadataJSON(details.Metadata); err == nil {
		inputs.metadata = string(metadataJSON)
	}
	sha, _, _ := db.GetPullRequestSHAs(number, repo)
	return inputs, sha, nil
}

// pluginArgs is a plugin's command line for a run of callType: the PR it is
// about and why it runs, then the inputs its config includes.
func pluginArgs(plugin config.Plugin, owner, repo string, number int, callType PluginCallType, inputs pluginInputs) []string {
	args := []string{
		"--owner", owner,
		"--repo", repo,
		"--number", fmt.Sprintf("%d", number),
		"--call-type", string(callType),
	}
	if plugin.IncludeDiff {
		args = append(args, "--diff", inputs.diff)
	}
	if plugin.IncludeComments {
		args = append(args, "--comments", inputs.comments)
	}
	if plugin.IncludeHeaders {
		args = append(args, "--headers", inputs.metadata)
	}
	if plugin.IncludeBranch {
		args = append(args, "--branch", inputs.branch)
	}
	return args
}

// pluginEnv is what a plugin's environment adds to the server's: the LLM
// backend its entry names (config.Plugin.Env), and the decisions API the
// server is configured to ask (decisionsProvider), for a plugin that asks one
// (pluginkit.DecisionsFromEnv).
func pluginEnv(cfg config.Config, plugin config.Plugin) []string {
	return append(plugin.Env(), config.PluginDecisionsProviderEnv+"="+decisionsProvider(cfg))
}

// inputFileFlags are the inputs that can outgrow a command line, with the flag
// that names a file holding each instead (see pluginkit.RegisterInputFlags).
var inputFileFlags = map[string]string{
	"--diff":     "--diff-file",
	"--headers":  "--headers-file",
	"--comments": "--comments-file",
}

// maxInlineInput is the longest input left on the command line of a run whose
// inputs were too much for one, so that a plugin is only passed the flags for
// files it needs: a large PR's diff, usually, and not its metadata.
const maxInlineInput = 32 << 10

// runPluginProcess runs a plugin with args (pluginArgs), bounded by
// pluginTimeout, logging whatever it wrote to stderr.
//
// Its inputs go on the command line, which every plugin reads, unless the
// system refuses one that long: Linux allows no argument of 128 KiB or more,
// macOS no command line past 1 MiB. Then the long ones are passed in files.
// Refusing comes before anything runs, so the plugin runs once either way.
func runPluginProcess(plugin config.Plugin, args []string) (subprocess.Output, error) {
	run := func(args []string) (subprocess.Output, error) {
		return subprocess.Run(context.Background(), subprocess.Command{
			Name:    plugin.Command,
			Args:    args,
			Env:     pluginEnv(config.C(), plugin),
			Timeout: pluginTimeout,
		})
	}
	out, err := run(args)
	if errors.Is(err, syscall.E2BIG) {
		out, err = runWithInputFiles(plugin, args, run)
	}
	if out.Stderr != "" {
		slog.Warn("Plugin stderr", "plugin", plugin.Name, "stderr", out.Stderr)
	}
	return out, err
}

// runWithInputFiles runs a plugin with the inputs too long for a command line
// in files, there until it exits. A failure says how it was run: a plugin that
// doesn't know the flags fails on them.
func runWithInputFiles(plugin config.Plugin, args []string, run func([]string) (subprocess.Output, error)) (subprocess.Output, error) {
	dir, err := os.MkdirTemp("", "crs-plugin-")
	if err != nil {
		return subprocess.Output{}, fmt.Errorf("the PR's inputs are too long for a command line, and passing them in files failed: %w", err)
	}
	defer os.RemoveAll(dir)

	args = slices.Clone(args)
	var passed []string
	for i := 0; i+1 < len(args); i += 2 { // each flag, then its value
		fileFlag, ok := inputFileFlags[args[i]]
		if !ok || len(args[i+1]) <= maxInlineInput {
			continue
		}
		path := filepath.Join(dir, strings.TrimPrefix(args[i], "--"))
		if err := os.WriteFile(path, []byte(args[i+1]), 0o600); err != nil {
			return subprocess.Output{}, fmt.Errorf("the PR's inputs are too long for a command line, and passing them in files failed: %w", err)
		}
		args[i], args[i+1] = fileFlag, path
		passed = append(passed, fileFlag)
	}
	slog.Info("Passing a plugin's inputs in files: they are too long for a command line", "plugin", plugin.Name, "flags", passed)
	out, err := run(args)
	if err != nil {
		err = fmt.Errorf("%w (the PR is too large for a command line, so the plugin was passed %s, which it has to support)", err, strings.Join(passed, ", "))
	}
	return out, err
}

// pluginErrorResult is what a failed run stores as the plugin's result: the
// error, and what the plugin printed before it.
func pluginErrorResult(err error, out subprocess.Output) string {
	return fmt.Sprintf("Error: %v\nStderr: %s\nStdout: %s", err, out.Stderr, out.Stdout)
}

// pluginMetadataJSON is a PR's metadata as plugins (--headers) and AI
// features (ai.Request.MetadataJSON) are shown it: without the auto-approve
// verdict, which is the server's judgement of the PR rather than part of it. A
// check shown the last verdict could lean toward it, and the next decision
// reads that check.
func pluginMetadataJSON(md PRMetadata) ([]byte, error) {
	md.AutoApprove = nil
	md.Pinned = false
	md.DiffBreakdown = nil
	return json.Marshal(md)
}

// runSettled reports whether the stored result for a plugin settles an
// unforced run of callType at sha, so that run isn't made: any result at sha
// does - pending (an intermediate response a poll follows included), success
// or error - apart from the "deferred" placeholder and
// a pending row whose run was lost (pendingRunLost), except that an automatic
// result doesn't settle a requested run. That is the run a section that
// always runs the plugin makes in place of the automatic one, which a PR new
// to the section has had by the time the section is written. A result stored
// before call types were (an empty one) settles either, as it did then. A
// failed read settles nothing: the plugin runs.
func runSettled(owner, repo string, number int, plugin, sha string, callType PluginCallType) bool {
	row, ok, err := config.C().DB.GetPluginResultRow(owner, repo, number, plugin)
	if err != nil {
		slog.Error("Failed to get stored SHA for plugin", "plugin", plugin, "error", err)
		return false
	}
	if !ok || row.SHA == "" || row.SHA != sha || row.Status == "deferred" || pendingRunLost(row) {
		return false
	}
	return callType == PluginCallAutomatic || row.CallType != string(PluginCallAutomatic)
}

// executePlugin runs a single plugin binary and stores its result. callType
// says why the run was triggered and is what the plugin is told. force says
// someone is waiting on the run: it executes at once, even when a result for
// this SHA is stored. An unforced run executes once per SHA (see runSettled)
// and waits its turn behind the other background runs. A run that answers
// with an intermediate response is stored as still pending and polled until
// it gives a final one (see plugin_polling.go).
func executePlugin(plugin config.Plugin, owner, repo string, number int, sha string, diff string, commentsJSON string, metadataJSON string, branch string, callType PluginCallType, force bool) {
	inputs := pluginInputs{diff: diff, comments: commentsJSON, metadata: metadataJSON, branch: branch}
	if !force {
		key := fmt.Sprintf("%s/%s#%d/%s@%s/%s", owner, repo, number, plugin.Name, sha, callType)
		if _, queued := queuedPluginRuns.LoadOrStore(key, struct{}{}); queued {
			slog.Debug("Skipping plugin execution - already queued for this SHA", "plugin", plugin.Name, "sha", sha, "call_type", callType)
			return
		}
		defer queuedPluginRuns.Delete(key)

		if runSettled(owner, repo, number, plugin.Name, sha, callType) {
			slog.Debug("Skipping plugin execution - SHA unchanged", "plugin", plugin.Name, "sha", sha, "call_type", callType)
			// The result settling it may be an intermediate response whose
			// poll went away with its process: poll it from here.
			resumeOrphanedPoll(plugin, owner, repo, number, sha, inputs)
			return
		}
	}

	if force {
		slog.Info("Forcing plugin execution", "plugin", plugin.Name, "call_type", callType)
	} else {
		// Automatic runs wait their turn so a burst of them can't starve the
		// foreground. The slot is held only for the subprocess itself.
		automaticPluginSlots <- struct{}{}
		defer func() { <-automaticPluginSlots }()
		// Look again: while this run waited, one that settles it may have
		// started - a section's explicit run overtaking the automatic one,
		// or another crs process's run of the plugin.
		if runSettled(owner, repo, number, plugin.Name, sha, callType) {
			slog.Debug("Skipping plugin execution - settled while queued", "plugin", plugin.Name, "sha", sha, "call_type", callType)
			return
		}
	}

	// Set status to pending
	written, err := storePluginResult(owner, repo, number, plugin.Name, "", pluginStatusPending, sha, callType)
	if err != nil {
		slog.Error("Failed to set plugin status to pending", "plugin", plugin.Name, "error", err)
	} else if !written {
		// A requested run for this head started since runSettled looked.
		slog.Debug("Skipping plugin execution - a requested run took over", "plugin", plugin.Name, "sha", sha)
		return
	}

	out, err := runPluginProcess(plugin, pluginArgs(plugin, owner, repo, number, callType, inputs))
	resultStr := out.Stdout
	if err != nil {
		slog.Error("Plugin execution failed", "plugin", plugin.Name, "error", err, "call_type", callType, "stderr", out.Stderr)
		if _, upsertErr := storePluginResult(owner, repo, number, plugin.Name, pluginErrorResult(err, out), pluginStatusError, sha, callType); upsertErr != nil {
			slog.Error("Failed to store plugin error result", "plugin", plugin.Name, "error", upsertErr)
		}
		return
	}

	slog.Info("Plugin executed", "plugin", plugin.Name, "result_len", len(resultStr), "sha", sha, "call_type", callType)

	// The plugin started work that outlives it: keep the run pending, showing
	// what the plugin said so far, and poll it for the rest.
	if response := ParsePluginOutput(resultStr); response.Intermediate() {
		written, err := storePluginResult(owner, repo, number, plugin.Name, resultStr, pluginStatusPending, sha, callType)
		if err != nil {
			slog.Error("Failed to store plugin intermediate result", "plugin", plugin.Name, "error", err)
			return
		}
		if written {
			startPolling(&pluginPoll{
				plugin: plugin, owner: owner, repo: repo, number: number, sha: sha,
				callType: callType, force: force, inputs: inputs,
				result: resultStr, token: response.PollToken,
			})
		}
		return
	}

	// Store result
	_, err = storePluginResult(owner, repo, number, plugin.Name, resultStr, pluginStatusSuccess, sha, callType)
	if err != nil {
		slog.Error("Failed to store plugin result", "plugin", plugin.Name, "error", err)
	}
}

// storePluginResult writes a plugin's result for a PR and tells a subscribed
// client its plugin output changed. Every write of a result goes through
// here, so a client showing the output never has to poll for it. An automatic
// run's result that a requested run's for the same head keeps out (see
// database.UpsertPluginResult) is neither stored nor announced; written says
// whether it was.
func storePluginResult(owner, repo string, number int, plugin, result, status, sha string, callType PluginCallType) (written bool, err error) {
	written, err = config.C().DB.UpsertPluginResult(owner, repo, number, plugin, result, status, sha, string(callType))
	if err != nil || !written {
		return written, err
	}
	notifyPluginOutputChanged(owner, repo, number, plugin, status)
	// A check landing may be the last one an auto-approve decision waits for.
	if status != pluginStatusPending {
		go checkAutoApprove(owner, repo, number)
	}
	return true, nil
}
