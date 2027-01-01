package database

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestMarkPluginDeferredKeepsAResultForTheSameHead(t *testing.T) {
	db := newTestDB(t)
	state := func() (string, string) {
		t.Helper()
		sha, status, _, err := db.GetPluginResultState("owner", "repo", 1, "style")
		if err != nil {
			t.Fatal(err)
		}
		return sha, status
	}

	if sha, status := state(); sha != "" || status != "" {
		t.Fatalf("state before any write = %q/%q, want empty", sha, status)
	}

	if written, err := db.MarkPluginDeferred("owner", "repo", 1, "style", "sha-1"); err != nil || !written {
		t.Fatalf("first placeholder: written %v, err %v", written, err)
	}
	if sha, status := state(); sha != "sha-1" || status != "deferred" {
		t.Errorf("state = %q/%q, want sha-1/deferred", sha, status)
	}

	// A run someone asked for at this head is kept...
	if _, err := db.UpsertPluginResult("owner", "repo", 1, "style", "report", "success", "sha-1", "explicit"); err != nil {
		t.Fatal(err)
	}
	if written, err := db.MarkPluginDeferred("owner", "repo", 1, "style", "sha-1"); err != nil || written {
		t.Fatalf("placeholder over a result at the same head: written %v, err %v", written, err)
	}
	if sha, status := state(); sha != "sha-1" || status != "success" {
		t.Errorf("state = %q/%q, want the success kept", sha, status)
	}

	// ...while a result for an older head is replaced.
	if written, err := db.MarkPluginDeferred("owner", "repo", 1, "style", "sha-2"); err != nil || !written {
		t.Fatalf("placeholder for a new head: written %v, err %v", written, err)
	}
	results, _ := db.GetPluginResults("owner", "repo", 1)
	if got := results["style"]; got.Status != "deferred" || got.Result != "" {
		t.Errorf("result = %+v, want an empty deferred placeholder", got)
	}
}

func TestSectionsHoldingItem(t *testing.T) {
	db := newTestDB(t)
	team, err := db.GetOrCreateSection("Team", 0)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := db.GetOrCreateSection("Mine", 0)
	if err != nil {
		t.Fatal(err)
	}
	const id = "C-Hipple/code-review-server-7"
	if _, err := db.UpsertItemWithWorkflow(team.ID, id, "TODO", "t", nil, nil, 0, "team"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertItemWithWorkflow(mine.ID, id, "TODO", "t", nil, nil, 0, "mine"); err != nil {
		t.Fatal(err)
	}

	// Any spelling of the owner and repo finds it.
	got, err := db.SectionsHoldingItem("c-hipple/code-review-server-7")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Mine", "Team"}; !slices.Equal(got, want) {
		t.Errorf("sections = %v, want %v", got, want)
	}

	// An item no workflow claims any more is on its way out.
	if err := db.RemoveWorkflowFromItem(mine.ID, id, "mine"); err != nil {
		t.Fatal(err)
	}
	got, _ = db.SectionsHoldingItem(id)
	if want := []string{"Team"}; !slices.Equal(got, want) {
		t.Errorf("sections after the release = %v, want %v", got, want)
	}
	if got, _ := db.SectionsHoldingItem("C-Hipple/code-review-server-8"); len(got) != 0 {
		t.Errorf("another PR is in %v, want none", got)
	}
}

func TestUpsertPluginResultKeepsARequestedRunFromAnAutomaticOne(t *testing.T) {
	db := newTestDB(t)
	upsert := func(result, sha, callType string) bool {
		t.Helper()
		written, err := db.UpsertPluginResult("owner", "repo", 1, "validator", result, "success", sha, callType)
		if err != nil {
			t.Fatal(err)
		}
		return written
	}
	stored := func() string {
		t.Helper()
		results, _ := db.GetPluginResults("owner", "repo", 1)
		return results["validator"].Result
	}

	// An automatic run that finishes after the explicit one a section made
	// in its place at the same head doesn't replace it...
	if !upsert("started", "sha-1", "explicit") {
		t.Fatal("the first write wasn't written")
	}
	if upsert("report", "sha-1", "automatic") {
		t.Error("an automatic result replaced an explicit one at the same head")
	}
	if got := stored(); got != "started" {
		t.Errorf("result = %q, want the explicit run's kept", got)
	}
	// ...though anything else for that head does,
	if !upsert("rerun", "sha-1", "rerun") || stored() != "rerun" {
		t.Errorf("a rerun at the same head wasn't written: %q", stored())
	}
	// and an automatic result for a new head does.
	if !upsert("next", "sha-2", "automatic") || stored() != "next" {
		t.Errorf("an automatic result for a new head wasn't written: %q", stored())
	}
	if _, _, callType, _ := db.GetPluginResultState("owner", "repo", 1, "validator"); callType != "automatic" {
		t.Errorf("call type = %q, want automatic", callType)
	}
}

func TestReplacePolledPluginResultOnlyReplacesTheResultAPollFollows(t *testing.T) {
	const polled = `{"result_state": "intermediate", "poll_token": "job-1"}`
	tests := []struct {
		name                string
		result, status, sha string
		callType            string
		missing, staleStamp bool
		wantReplaced        bool
	}{
		{name: "the result it follows", result: polled, status: "pending", sha: "sha-1", callType: "automatic", wantReplaced: true},
		{name: "cleared by a rerun", missing: true},
		{name: "a newer answer from another poll", result: `{"result_state": "intermediate", "poll_token": "job-2"}`, status: "pending", sha: "sha-1", callType: "automatic"},
		{name: "the same answer, rewritten by another poll", result: polled, status: "pending", sha: "sha-1", callType: "automatic", staleStamp: true},
		{name: "a run at a newer head", result: polled, status: "pending", sha: "sha-2", callType: "automatic"},
		{name: "a requested run's", result: polled, status: "pending", sha: "sha-1", callType: "rerun"},
		{name: "already final", result: polled, status: "success", sha: "sha-1", callType: "automatic"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newTestDB(t)
			var seen string
			if !tt.missing {
				if _, err := db.UpsertPluginResult("owner", "repo", i, "p", tt.result, tt.status, tt.sha, tt.callType); err != nil {
					t.Fatal(err)
				}
				row, _, _ := db.GetPluginResultRow("owner", "repo", i, "p")
				seen = row.Stamp
			}
			if tt.staleStamp {
				if _, _, err := db.ReplacePolledPluginResult("owner", "repo", i, "p", "sha-1", "automatic", polled, seen, polled, "pending"); err != nil {
					t.Fatal(err)
				}
			}
			stamp, replaced, err := db.ReplacePolledPluginResult("owner", "repo", i, "p", "sha-1", "automatic", polled, seen, "Done", "success")
			if err != nil || replaced != tt.wantReplaced {
				t.Fatalf("replaced %v, err %v; want %v", replaced, err, tt.wantReplaced)
			}
			row, ok, _ := db.GetPluginResultRow("owner", "repo", i, "p")
			switch {
			case tt.missing && ok:
				t.Errorf("wrote %+v over a cleared result", row)
			case tt.wantReplaced && (row.Result != "Done" || row.Status != "success" || row.CallType != "automatic" || row.Stamp != stamp):
				t.Errorf("stored %+v, stamp %q", row, stamp)
			case !tt.missing && !tt.wantReplaced && (row.Result != tt.result || row.Status != tt.status):
				t.Errorf("replaced %+v", row)
			}
		})
	}
}

// The stamp a poll writes reads back as the same time, so a polled row's age
// is still known.
func TestReplacePolledPluginResultStampReadsAsItsTime(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.UpsertPluginResult("owner", "repo", 1, "p", "polled", "pending", "sha-1", "automatic"); err != nil {
		t.Fatal(err)
	}
	row, _, _ := db.GetPluginResultRow("owner", "repo", 1, "p")
	if row.UpdatedAt.IsZero() || time.Since(row.UpdatedAt) > time.Minute {
		t.Fatalf("CURRENT_TIMESTAMP row: stamp %q reads as %v", row.Stamp, row.UpdatedAt)
	}
	before := time.Now().UTC()
	stamp, written, err := db.ReplacePolledPluginResult("owner", "repo", 1, "p", "sha-1", "automatic", "polled", row.Stamp, "polled", "pending")
	if err != nil || !written {
		t.Fatalf("written %v, err %v", written, err)
	}
	row, _, _ = db.GetPluginResultRow("owner", "repo", 1, "p")
	if row.Stamp != stamp || row.UpdatedAt.Before(before.Truncate(time.Microsecond)) || time.Since(row.UpdatedAt) > time.Minute {
		t.Errorf("stamp %q (wrote %q) reads as %v", row.Stamp, stamp, row.UpdatedAt)
	}
}

func TestPendingPluginResultsListsEveryPendingResult(t *testing.T) {
	db := newTestDB(t)
	db.UpsertPluginResult("owner", "repo", 1, "running", "", "pending", "sha-1", "automatic")
	db.UpsertPluginResult("owner", "repo", 2, "polled", `{"result_state": "intermediate"}`, "pending", "sha-2", "rerun")
	db.UpsertPluginResult("owner", "repo", 1, "done", "report", "success", "sha-1", "automatic")
	db.MarkPluginDeferred("owner", "repo", 1, "later", "sha-1")

	pending, err := db.PendingPluginResults()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range pending {
		got = append(got, fmt.Sprintf("%s/%s#%d %s %s %s", p.Owner, p.Repo, p.PRNumber, p.Plugin, p.SHA, p.CallType))
	}
	slices.Sort(got)
	want := []string{"owner/repo#1 running sha-1 automatic", "owner/repo#2 polled sha-2 rerun"}
	if !slices.Equal(got, want) {
		t.Errorf("pending = %q, want %q", got, want)
	}
}

func TestGetPluginResultStatesLeavesOutWhatAFinishedRunSaid(t *testing.T) {
	db := newTestDB(t)
	db.UpsertPluginResult("owner", "repo", 1, "done", "a long report", "success", "sha-1", "automatic")
	db.UpsertPluginResult("owner", "repo", 1, "failed", "a stack trace", "error", "sha-1", "explicit")
	db.UpsertPluginResult("owner", "repo", 1, "polled", `{"result_state": "intermediate"}`, "pending", "sha-2", "rerun")
	db.MarkPluginDeferred("owner", "repo", 1, "later", "sha-2")
	db.UpsertPluginResult("owner", "repo", 2, "elsewhere", "another PR's", "success", "sha-9", "automatic")

	states, err := db.GetPluginResultStates("owner", "repo", 1)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.GetPluginResultRows("owner", "repo", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 4 || len(rows) != 4 {
		t.Fatalf("%d states and %d rows, want 4 of each", len(states), len(rows))
	}
	for name, row := range rows {
		want := row
		if name != "polled" {
			want.Result = ""
		}
		if states[name] != want {
			t.Errorf("%s = %+v, want %+v", name, states[name], want)
		}
	}
	if rows["done"].Result != "a long report" || states["polled"].Result == "" {
		t.Errorf("rows = %+v, states = %+v", rows, states)
	}
}
