package server

// Polling plugins that start long jobs
//
// A plugin whose work outlives its process - it kicks off a CI job, a remote
// agent, a queued analysis - answers its run as soon as the job has started,
// with an intermediate response ("result_state": "intermediate", see
// plugin_contract.go) that may carry a poll token naming the job.
// executePlugin stores it as the plugin's result, still pending, and hands it
// to a pluginPoll, which runs the plugin again every pluginPollInterval with
// --call-type poll and --poll-token set to the latest intermediate response's
// token, and the run's other inputs. An answer that is intermediate again
// replaces the stored one and polling goes on. A final answer is stored as the
// run's result (success), and a failed poll as its error. Either one ends
// polling. So does the stored result moving on without the poll (a rerun
// clearing it, or a run at a newer head or one someone asked for replacing
// it), and so does maxPluginPollDuration of intermediate answers.
//
// A poll lives in this process's memory, and the stored result is what lets
// another process pick it up. A server starting up resumes every intermediate
// result at its PR's head (ResumePluginPolls). A server running a PR's plugins
// takes over a result that no poll has rewritten for orphanedPollAfter, because
// the process polling it exited (resumeOrphanedPoll). Taking over a result that
// another running server still polls is harmless: each write requires the
// row's stamp to be the one its poll last saw, so whichever poll writes first
// moves the stamp on, and the other stops.

import (
	"crs/config"
	"crs/database"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// pluginPollInterval is how long the server waits after a plugin's
// intermediate response before it polls the plugin again. A variable so
// tests can shorten it.
var pluginPollInterval = 30 * time.Second

// maxPluginPollDuration is how long the server keeps polling a plugin that
// keeps answering intermediate responses before it gives up and stores an
// error: a backstop for a job that never finishes, or a plugin that never
// says so. Counted from when this process started polling. A variable so tests
// can shorten it.
var maxPluginPollDuration = 6 * time.Hour

// orphanedPollAfter is how long an intermediate result can go without a poll
// rewriting it before a server running the PR's plugins takes the polling
// over. Each poll rewrites it, even with the same answer, so this is longer
// than the gap between two polls (the interval, plus a poll that runs to the
// plugin timeout), with a minute to spare. A poll held up waiting for an
// automatic-run slot can outlast it. The two polls then running settle
// between themselves: the first to write moves the row's stamp, and the
// other stops (pluginPoll.store). A variable so tests can shorten it.
var orphanedPollAfter = pluginPollInterval + pluginTimeout + time.Minute

// activePluginPolls holds the poll this process runs for each PR's plugin,
// keyed by pollKey: at most one, the one following the stored result.
var activePluginPolls sync.Map

func pollKey(owner, repo string, number int, plugin string) string {
	return fmt.Sprintf("%s/%s#%d/%s", owner, repo, number, plugin)
}

// pluginPoll follows one run's intermediate response until the plugin gives a
// final one.
type pluginPoll struct {
	plugin config.Plugin
	owner  string
	repo   string
	number int
	// sha is the head the run is for, and callType why it was made: what
	// its stored result keeps, whatever the polls are told.
	sha      string
	callType PluginCallType
	// force says someone is waiting on the run: its polls skip the
	// automatic-run queue, as the run did.
	force bool
	// inputs are the run's, handed to each poll as they were to the run.
	inputs pluginInputs
	// result is the stored intermediate response, and stamp the row's
	// updated_at as this poll last wrote or read it. A poll's answer replaces
	// the response only while both are still what is stored.
	result string
	stamp  string
	// token is what the latest intermediate response asked to be handed back.
	token string
	// interval is the wait before each poll and limit how long polling goes
	// on: pluginPollInterval and maxPluginPollDuration as of started, when the
	// poll began.
	interval time.Duration
	limit    time.Duration
	started  time.Time
}

// begin starts p's clock.
func (p *pluginPoll) begin() {
	p.interval, p.limit, p.started = pluginPollInterval, maxPluginPollDuration, time.Now()
}

func (p *pluginPoll) key() string {
	return pollKey(p.owner, p.repo, p.number, p.plugin.Name)
}

// startPolling polls a run's intermediate response in the background, once
// its stored row is found. It replaces any poll this process was running for
// the PR's plugin, whose result the run has just replaced.
func startPolling(p *pluginPoll) {
	row, ok, err := config.C().DB.GetPluginResultRow(p.owner, p.repo, p.number, p.plugin.Name)
	if err != nil || !ok || !p.follows(row) {
		slog.Debug("Not polling a plugin: its intermediate response was replaced as it was stored", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number, "error", err)
		return
	}
	p.stamp = row.Stamp
	p.begin()
	activePluginPolls.Store(p.key(), p)
	slog.Info("Plugin answered with an intermediate response, polling it", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number, "sha", p.sha, "interval", p.interval)
	go p.run()
}

// adoptPoll polls a stored intermediate response in the background, unless
// this process already runs a poll for the PR's plugin. It reports whether it
// started one.
func adoptPoll(p *pluginPoll) bool {
	p.begin()
	if _, polling := activePluginPolls.LoadOrStore(p.key(), p); polling {
		return false
	}
	go p.run()
	return true
}

// adoptedPoll is a poll that follows a stored intermediate response: the
// run's call type and the poll token are read from the stored row. Nobody is
// known to be waiting on it, so it queues like an automatic run.
func adoptedPoll(plugin config.Plugin, owner, repo string, number int, row database.PluginResultRow, inputs pluginInputs) *pluginPoll {
	return &pluginPoll{
		plugin: plugin, owner: owner, repo: repo, number: number, sha: row.SHA,
		callType: PluginCallType(row.CallType), inputs: inputs,
		result: row.Result, stamp: row.Stamp, token: ParsePluginOutput(row.Result).PollToken,
	}
}

func (p *pluginPoll) run() {
	defer activePluginPolls.CompareAndDelete(p.key(), p)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("Plugin poll panicked", "plugin", p.plugin.Name, "panic", r)
		}
	}()
	for {
		time.Sleep(p.interval)
		if !p.current() {
			slog.Debug("Plugin poll ended: its result was replaced", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number)
			return
		}
		if time.Since(p.started) >= p.limit {
			slog.Warn("Gave up polling a plugin", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number)
			p.store(fmt.Sprintf("Error: gave up polling: the plugin was still answering intermediate responses after %s.\nLast response:\n%s",
				p.limit, p.result), pluginStatusError)
			return
		}
		if !p.pollOnce() {
			return
		}
	}
}

// current reports whether p is still this process's poll for its plugin and
// its result is still the one stored, as p last wrote or read it. A failed
// read says it is: the write that follows checks again.
func (p *pluginPoll) current() bool {
	if v, ok := activePluginPolls.Load(p.key()); !ok || v != p {
		return false
	}
	row, ok, err := config.C().DB.GetPluginResultRow(p.owner, p.repo, p.number, p.plugin.Name)
	if err != nil {
		slog.Error("Failed to read the plugin result a poll follows", "plugin", p.plugin.Name, "error", err)
		return true
	}
	return ok && p.follows(row) && row.Stamp == p.stamp
}

// follows reports whether row holds the intermediate response p follows: the
// same head, call type and output, still pending.
func (p *pluginPoll) follows(row database.PluginResultRow) bool {
	return row.SHA == p.sha && row.Status == pluginStatusPending &&
		row.CallType == string(p.callType) && row.Result == p.result
}

// pollOnce runs the plugin once with --call-type poll and stores what it
// answered. It reports whether to poll again: only after another intermediate
// response that was stored, or when storing failed.
func (p *pluginPoll) pollOnce() bool {
	if !p.force {
		// Polls queue with the other background runs, as the run did.
		automaticPluginSlots <- struct{}{}
		defer func() { <-automaticPluginSlots }()
		if !p.current() {
			return false
		}
	}

	args := append(pluginArgs(p.plugin, p.owner, p.repo, p.number, PluginCallPoll, p.inputs), "--poll-token", p.token)
	out, err := runPluginProcess(p.plugin, args)
	if err != nil {
		slog.Error("Plugin poll failed", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number, "error", err, "stderr", out.Stderr)
		_, storeErr := p.store(pluginErrorResult(err, out), pluginStatusError)
		return storeErr != nil
	}

	response := ParsePluginOutput(out.Stdout)
	if !response.Intermediate() {
		slog.Info("Plugin poll finished", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number, "result_len", len(out.Stdout), "sha", p.sha)
		_, storeErr := p.store(out.Stdout, pluginStatusSuccess)
		return storeErr != nil
	}
	written, storeErr := p.store(out.Stdout, pluginStatusPending)
	if written {
		p.token = response.PollToken
	}
	return written || storeErr != nil
}

// store writes a poll's answer in place of the result p follows, if that is
// still the stored result with the stamp p last saw, and announces it when it
// changed anything. It reports whether it wrote. When it didn't, another run
// replaced the result or another poll rewrote it, and p is done. A failed
// write is logged and returned; the next poll asks again.
func (p *pluginPoll) store(result, status string) (bool, error) {
	stamp, written, err := config.C().DB.ReplacePolledPluginResult(p.owner, p.repo, p.number, p.plugin.Name, p.sha, string(p.callType), p.result, p.stamp, result, status)
	if err != nil {
		slog.Error("Failed to store a plugin poll's answer", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number, "error", err)
		return false, err
	}
	if !written {
		slog.Debug("Plugin poll ended: its result was replaced", "plugin", p.plugin.Name, "repo", p.repo, "pr", p.number)
		return false, nil
	}
	changed := result != p.result || status != pluginStatusPending
	p.result, p.stamp = result, stamp
	if changed {
		notifyPluginOutputChanged(p.owner, p.repo, p.number, p.plugin.Name, status)
		// Another intermediate response leaves a check running, as it was.
		if status != pluginStatusPending {
			go followCheck(p.owner, p.repo, p.number, p.plugin.Name, status)
		}
	}
	return true, nil
}

// polledResult reports whether a stored row is an intermediate response: a
// pending result that says it is one. A run's own pending row is empty.
func polledResult(row database.PluginResultRow) bool {
	return row.Status == pluginStatusPending && row.Result != "" && ParsePluginOutput(row.Result).Intermediate()
}

// orphanedPollRow returns the plugin's stored result for a PR when it is an
// intermediate response at sha that no poll follows: none in this process,
// and no other process has rewritten it for orphanedPollAfter.
func orphanedPollRow(owner, repo string, number int, plugin, sha string) (database.PluginResultRow, bool) {
	if _, polling := activePluginPolls.Load(pollKey(owner, repo, number, plugin)); polling {
		return database.PluginResultRow{}, false
	}
	row, ok, err := config.C().DB.GetPluginResultRow(owner, repo, number, plugin)
	if err != nil || !ok || row.SHA != sha || !polledResult(row) {
		return database.PluginResultRow{}, false
	}
	if row.UpdatedAt.IsZero() || time.Since(row.UpdatedAt) <= orphanedPollAfter {
		return database.PluginResultRow{}, false
	}
	return row, true
}

// orphanedPoll reports whether the plugin's stored result for a PR is an
// intermediate response at sha that no poll follows (orphanedPollRow).
func orphanedPoll(owner, repo string, number int, plugin, sha string) bool {
	_, ok := orphanedPollRow(owner, repo, number, plugin, sha)
	return ok
}

// resumeOrphanedPoll polls the plugin's stored result for a PR from this
// process when it is an intermediate response at sha that no poll follows:
// the process polling it exited. executePlugin calls it for a run that the
// stored result settles, passing the inputs of the run it isn't making.
func resumeOrphanedPoll(plugin config.Plugin, owner, repo string, number int, sha string, inputs pluginInputs) {
	row, ok := orphanedPollRow(owner, repo, number, plugin.Name, sha)
	if !ok {
		return
	}
	if adoptPoll(adoptedPoll(plugin, owner, repo, number, row, inputs)) {
		slog.Info("Took over polling a plugin whose poll stopped", "plugin", plugin.Name, "repo", repo, "pr", number, "sha", sha)
	}
}

// ResumePluginPolls picks up the polls an earlier server left, in the
// background: every stored intermediate response at its PR's current head,
// for a plugin still configured. One for an older head is left for the PR's
// next plugin run to replace. RunServer calls it as the server starts.
//
// A row that was rewritten moments ago may be another running server's poll
// rather than a dead one's. It is taken over all the same, so that a
// restarted server doesn't wait out orphanedPollAfter for its own polls. The
// two polls then settle at the first write (pluginPoll.store).
func ResumePluginPolls() {
	db := config.C().DB
	if db == nil {
		return
	}
	stored, err := db.PendingPluginResults()
	if err != nil {
		slog.Error("Failed to read the plugin results to resume polling", "error", err)
		return
	}
	plugins := map[string]config.Plugin{}
	for _, plugin := range config.C().Plugins {
		plugins[plugin.Name] = plugin
	}
	for _, s := range stored {
		plugin, configured := plugins[s.Plugin]
		if !configured || !polledResult(s.PluginResultRow) {
			continue
		}
		inputs, head, err := pluginInputsFromCaches(s.Owner, s.Repo, s.PRNumber)
		if err != nil {
			slog.Error("Failed to gather a polled plugin's inputs", "plugin", s.Plugin, "repo", s.Repo, "pr", s.PRNumber, "error", err)
			continue
		}
		if head != s.SHA {
			continue
		}
		if adoptPoll(adoptedPoll(plugin, s.Owner, s.Repo, s.PRNumber, s.PluginResultRow, inputs)) {
			slog.Info("Resumed polling a plugin", "plugin", s.Plugin, "repo", s.Repo, "pr", s.PRNumber, "sha", s.SHA)
		}
	}
}
