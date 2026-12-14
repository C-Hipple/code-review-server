package server

import (
	"crs/config"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fastPolls shortens the poll interval for a test, and stops the test's polls
// when it ends.
func fastPolls(t *testing.T, interval time.Duration) {
	t.Helper()
	saved := pluginPollInterval
	pluginPollInterval = interval
	t.Cleanup(func() {
		pluginPollInterval = saved
		activePluginPolls.Range(func(k, _ any) bool {
			activePluginPolls.Delete(k)
			return true
		})
	})
}

// intermediate is an intermediate response asking to be polled with token.
func intermediate(token, body string) string {
	return fmt.Sprintf(`{"result_state": "intermediate", "poll_token": %q, "body": {"body_type": "markdown", "body_content": %q}}`, token, body)
}

const finalAnswer = `{"body": {"body_type": "markdown", "body_content": "Done"}, "annotations": [{"filename": "a.go", "line": 3, "severity": "warning", "content": "look"}]}`

// say is a shell command printing s.
func say(s string) string {
	return "cat <<'EOF'\n" + s + "\nEOF"
}

// pollingScript writes a plugin that logs each invocation's arguments, one
// line per invocation, and answers the nth with the shell commands answers[n-1]
// (the last again past the end). It returns the plugin's path and its log.
func pollingScript(t *testing.T, answers ...string) (script, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "runs.log")
	count := filepath.Join(dir, "count")
	var b strings.Builder
	fmt.Fprintf(&b, "#!/bin/sh\necho \"$@\" >> %s\n", log)
	fmt.Fprintf(&b, "n=$(( $(cat %[1]s 2>/dev/null || echo 0) + 1 ))\necho $n > %[1]s\ncase $n in\n", count)
	for i, answer := range answers[:len(answers)-1] {
		fmt.Fprintf(&b, "%d)\n%s\n;;\n", i+1, answer)
	}
	fmt.Fprintf(&b, "*)\n%s\n;;\nesac\n", answers[len(answers)-1])
	script = filepath.Join(dir, "plugin.sh")
	if err := os.WriteFile(script, []byte(b.String()), 0o755); err != nil {
		t.Fatalf("failed to write plugin script: %v", err)
	}
	return script, log
}

// waitFor fails the test unless cond holds within a few seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func storedStatus(t *testing.T, owner, repo string, number int, plugin string) string {
	t.Helper()
	row, ok, err := config.C().DB.GetPluginResultRow(owner, repo, number, plugin)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return row.Status
}

func polling(owner, repo string, number int, plugin string) bool {
	_, ok := activePluginPolls.Load(pollKey(owner, repo, number, plugin))
	return ok
}

func TestPluginPolling_PollsAnIntermediateRunUntilItsFinalAnswer(t *testing.T) {
	fastPolls(t, 10*time.Millisecond)
	db := setupTestDB(t)
	script, log := pollingScript(t,
		say(intermediate("job-1", "Started")),
		say(intermediate("job-1", "Started")), // nothing new
		say(intermediate("job-2", "Halfway")),
		say(finalAnswer),
	)
	config.SetC(config.Config{DB: db, Plugins: []config.Plugin{{Name: "p", Command: script, IncludeBranch: true}}})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	out := subscribedNotifier(t)

	RunPlugins("owner", "repo", 1, "sha123", "", "", "", "main")
	waitFor(t, "the final answer", func() bool { return storedStatus(t, "owner", "repo", 1, "p") == "success" })
	waitFor(t, "the poll to end", func() bool { return !polling("owner", "repo", 1, "p") })

	got := runs(t, log)
	if len(got) != 4 {
		t.Fatalf("ran %d times, want the run and 3 polls: %q", len(got), got)
	}
	if !strings.Contains(got[0], "--call-type automatic") || strings.Contains(got[0], "--poll-token") {
		t.Errorf("the run was %q", got[0])
	}
	// Each poll hands back the token the latest intermediate answer gave,
	// along with the run's inputs.
	for i, token := range []string{"job-1", "job-1", "job-2"} {
		poll := got[i+1]
		for _, want := range []string{"--number 1 ", "--call-type poll", "--poll-token " + token, "--branch main"} {
			if !strings.Contains(poll, want) {
				t.Errorf("poll %d was %q, want %q in it", i+1, poll, want)
			}
		}
	}

	// The final answer is the run's result, which keeps the run's call type.
	row, _, _ := db.GetPluginResultRow("owner", "repo", 1, "p")
	if row.Result != finalAnswer+"\n" || row.SHA != "sha123" || row.CallType != "automatic" {
		t.Errorf("stored %+v", row)
	}
	results, _ := db.GetPluginResults("owner", "repo", 1)
	if output := parsePluginOutputs(results)["p"]; output.ResultState != "" || len(output.Annotations) != 1 {
		t.Errorf("served %+v", output)
	}

	// Announced as it started, at each new answer, and as it ended; an
	// answer that changed nothing isn't announced.
	if got, want := pluginStatuses(t, out, 50*time.Millisecond), map[string][]string{"p": {"pending", "pending", "pending", "success"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("announced %v, want %v", got, want)
	}
}

func TestPluginPolling_ServesTheIntermediateAnswerAsPending(t *testing.T) {
	fastPolls(t, time.Hour)
	db := setupTestDB(t)
	script, log := pollingScript(t, say(intermediate("job-1", "Started [job 1](https://ci.example/1)")))
	config.SetC(config.Config{DB: db, Plugins: []config.Plugin{{Name: "p", Command: script}}})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	RunPlugins("owner", "repo", 1, "sha123", "", "", "", "main")

	results, _ := db.GetPluginResults("owner", "repo", 1)
	output := parsePluginOutputs(results)["p"]
	if output.Status != "pending" || output.ResultState != "intermediate" || output.Body.BodyContent != "Started [job 1](https://ci.example/1)" {
		t.Errorf("served %+v", output)
	}
	if !polling("owner", "repo", 1, "p") {
		t.Error("nothing polls it")
	}
	// It settles the run: the PR's plugins running again start no new job.
	RunPlugins("owner", "repo", 1, "sha123", "", "", "", "main")
	if n := len(runs(t, log)); n != 1 {
		t.Errorf("ran %d times, want once", n)
	}
}

func TestPluginPolling_AFailedPollEndsItWithAnError(t *testing.T) {
	fastPolls(t, 10*time.Millisecond)
	db := setupTestDB(t)
	script, log := pollingScript(t, say(intermediate("job-1", "Started")), "echo lost the job; exit 3")
	config.SetC(config.Config{DB: db, Plugins: []config.Plugin{{Name: "p", Command: script}}})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	RunPluginsForce("owner", "repo", 1, "sha123", "", "", "", "main", true, nil)
	waitFor(t, "the poll to end", func() bool { return !polling("owner", "repo", 1, "p") })

	row, _, _ := db.GetPluginResultRow("owner", "repo", 1, "p")
	if row.Status != "error" || !strings.Contains(row.Result, "Stdout: lost the job") || row.CallType != "rerun" {
		t.Errorf("stored %+v", row)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(runs(t, log)); n != 2 {
		t.Errorf("ran %d times, want the run and one poll", n)
	}
}

func TestPluginPolling_EndsWhenARerunClearsTheResult(t *testing.T) {
	fastPolls(t, 50*time.Millisecond)
	db := setupTestDB(t)
	script, log := pollingScript(t, say(intermediate("job-1", "Started")))
	config.SetC(config.Config{DB: db, Plugins: []config.Plugin{{Name: "p", Command: script}}})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	RunPlugins("owner", "repo", 1, "sha123", "", "", "", "main")
	if err := db.DeletePluginResultsForPR("owner", "repo", 1, "p"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the poll to end", func() bool { return !polling("owner", "repo", 1, "p") })

	if n := len(runs(t, log)); n != 1 {
		t.Errorf("ran %d times, want no poll after the result was cleared", n)
	}
	if status := storedStatus(t, "owner", "repo", 1, "p"); status != "" {
		t.Errorf("the poll wrote %q back", status)
	}
}

func TestPluginPolling_LeavesAResultItNoLongerFollows(t *testing.T) {
	fastPolls(t, time.Hour)
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	first := intermediate("job-1", "Started")
	if _, err := db.UpsertPluginResult("owner", "repo", 1, "p", first, "pending", "sha-1", "automatic"); err != nil {
		t.Fatal(err)
	}
	p := &pluginPoll{plugin: config.Plugin{Name: "p"}, owner: "owner", repo: "repo", number: 1, sha: "sha-1", callType: PluginCallAutomatic, result: first}

	// A push: the run at the new head replaced it.
	if _, err := db.UpsertPluginResult("owner", "repo", 1, "p", "", "pending", "sha-2", "automatic"); err != nil {
		t.Fatal(err)
	}
	if written, err := p.store(finalAnswer, "success"); written || err != nil {
		t.Errorf("store() = %v, %v over a newer head's run", written, err)
	}
	row, _, _ := db.GetPluginResultRow("owner", "repo", 1, "p")
	if row.SHA != "sha-2" || row.Status != "pending" || row.Result != "" {
		t.Errorf("stored %+v", row)
	}
}

func TestPluginPolling_GivesUpAfterTheLongestItPolls(t *testing.T) {
	fastPolls(t, 10*time.Millisecond)
	saved := maxPluginPollDuration
	maxPluginPollDuration = 40 * time.Millisecond
	t.Cleanup(func() { maxPluginPollDuration = saved })
	db := setupTestDB(t)
	script, _ := pollingScript(t, say(intermediate("job-1", "Still going")))
	config.SetC(config.Config{DB: db, Plugins: []config.Plugin{{Name: "p", Command: script}}})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	RunPlugins("owner", "repo", 1, "sha123", "", "", "", "main")
	waitFor(t, "the poll to end", func() bool { return !polling("owner", "repo", 1, "p") })

	row, _, _ := db.GetPluginResultRow("owner", "repo", 1, "p")
	if row.Status != "error" || !strings.Contains(row.Result, "gave up") || !strings.Contains(row.Result, "Still going") {
		t.Errorf("stored %+v", row)
	}
}

func TestPendingRunLost_NeverLosesAnIntermediateResponse(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	saved := lostPendingAfter
	lostPendingAfter = time.Millisecond
	t.Cleanup(func() { lostPendingAfter = saved })
	db.UpsertPluginResult("owner", "repo", 1, "running", "", "pending", "sha-1", "automatic")
	db.UpsertPluginResult("owner", "repo", 1, "polled", intermediate("job-1", "Started"), "pending", "sha-1", "automatic")
	time.Sleep(10 * time.Millisecond)
	ageRows(t, "owner", "repo", 1)

	rows, _ := db.GetPluginResultRows("owner", "repo", 1)
	if !pendingRunLost(rows["running"]) {
		t.Error("an old run's pending row isn't lost")
	}
	if pendingRunLost(rows["polled"]) {
		t.Error("an intermediate response counts as lost")
	}
	if !runSettled("owner", "repo", 1, "polled", "sha-1", PluginCallAutomatic) {
		t.Error("an intermediate response doesn't settle the run")
	}
}

// ageRows makes a PR's stored plugin results an hour old.
func ageRows(t *testing.T, owner, repo string, number int) {
	t.Helper()
	if _, err := config.C().DB.Exec(`UPDATE PluginResults SET updated_at = datetime('now', '-1 hour') WHERE owner = ? AND repo = ? AND pr_number = ?`, owner, repo, number); err != nil {
		t.Fatal(err)
	}
}

func TestRunPlugins_TakesOverAPollItsProcessLeft(t *testing.T) {
	fastPolls(t, 10*time.Millisecond)
	db := setupTestDB(t)
	script, log := pollingScript(t, say(finalAnswer))
	config.SetC(config.Config{DB: db, Plugins: []config.Plugin{{Name: "p", Command: script}}})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	// Another process's run answered and is polling it.
	if _, err := db.UpsertPluginResult("owner", "repo", 1, "p", intermediate("job-7", "Started"), "pending", "sha123", "explicit"); err != nil {
		t.Fatal(err)
	}

	RunPlugins("owner", "repo", 1, "sha123", "", "", "", "main")
	time.Sleep(50 * time.Millisecond)
	if got := runs(t, log); len(got) != 0 {
		t.Fatalf("ran %q while another process polls it", got)
	}

	// That process went away: nothing has rewritten the result since.
	ageRows(t, "owner", "repo", 1)
	RunPlugins("owner", "repo", 1, "sha123", "", "", "", "main")
	waitFor(t, "the final answer", func() bool { return storedStatus(t, "owner", "repo", 1, "p") == "success" })

	got := runs(t, log)
	if len(got) != 1 || !strings.Contains(got[0], "--call-type poll --poll-token job-7") {
		t.Errorf("ran %q, want one poll for job-7", got)
	}
	if row, _, _ := db.GetPluginResultRow("owner", "repo", 1, "p"); row.CallType != "explicit" {
		t.Errorf("stored %+v, want the run's call type kept", row)
	}
}

func TestResumePluginPolls_PicksUpThePollsAtEachPRsHead(t *testing.T) {
	t.Setenv("CRS_HOME", t.TempDir())
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	fastPolls(t, 10*time.Millisecond)
	db := setupTestDB(t)
	current, currentLog := pollingScript(t, say(finalAnswer))
	stale, staleLog := pollingScript(t, say(finalAnswer))
	config.SetC(config.Config{DB: db, Plugins: []config.Plugin{
		{Name: "current", Command: current, IncludeBranch: true},
		{Name: "stale", Command: stale},
		{Name: "running", Command: stale},
	}})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	seedAIPR(t, db, aiTestComments(), aiThreadsJSON(false)) // head sha-1
	db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "current", intermediate("job-1", "Started"), "pending", "sha-1", "rerun")
	db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "stale", intermediate("job-0", "Started"), "pending", "sha-0", "automatic")
	db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "running", "", "pending", "sha-1", "automatic")
	db.UpsertPluginResult(aiOwner, aiRepo, aiNumber, "removed", intermediate("job-2", "Started"), "pending", "sha-1", "automatic")

	ResumePluginPolls()
	waitFor(t, "the resumed poll's answer", func() bool { return storedStatus(t, aiOwner, aiRepo, aiNumber, "current") == "success" })

	got := runs(t, currentLog)
	if len(got) != 1 || !strings.Contains(got[0], "--call-type poll") || !strings.Contains(got[0], "--branch alice/greeting --poll-token job-1") {
		t.Errorf("current ran %q, want one poll for job-1 with the PR's inputs", got)
	}
	// Only an intermediate response at the head, for a plugin still
	// configured, is polled.
	if got := runs(t, staleLog); len(got) != 0 {
		t.Errorf("ran %q", got)
	}
	for _, name := range []string{"stale", "running", "removed"} {
		if status := storedStatus(t, aiOwner, aiRepo, aiNumber, name); status != "pending" {
			t.Errorf("%s is %q, want left pending", name, status)
		}
	}
}

// A server that takes over a result another running server still polls (both
// resuming at startup, say) doesn't leave both polling the job: the first
// write moves the row's stamp on, and the other poll stops.
func TestPluginPolling_TwoPollsOfOneResultSettleAtTheFirstWrite(t *testing.T) {
	fastPolls(t, time.Hour)
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	started := intermediate("job-1", "Started")
	if _, err := db.UpsertPluginResult("owner", "repo", 1, "p", started, "pending", "sha-1", "automatic"); err != nil {
		t.Fatal(err)
	}
	row, _, _ := db.GetPluginResultRow("owner", "repo", 1, "p")
	plugin := config.Plugin{Name: "p"}
	mine := adoptedPoll(plugin, "owner", "repo", 1, row, pluginInputs{})
	theirs := adoptedPoll(plugin, "owner", "repo", 1, row, pluginInputs{})
	activePluginPolls.Store(mine.key(), mine)
	if !mine.current() {
		t.Fatal("a poll of the stored result isn't current")
	}

	// The other server polls first, with nothing new to say.
	if written, err := theirs.store(started, "pending"); !written || err != nil {
		t.Fatalf("their poll: written %v, err %v", written, err)
	}
	// This one finds the row moved on, and stops before or after polling.
	if mine.current() {
		t.Error("still current after another poll rewrote the row")
	}
	if written, err := mine.store(started, "pending"); written || err != nil {
		t.Errorf("my poll: written %v, err %v; want it to stop", written, err)
	}
	// The other carries on to the result.
	if written, err := theirs.store(finalAnswer, "success"); !written || err != nil {
		t.Errorf("their final answer: written %v, err %v", written, err)
	}
}
