package workflows

import (
	"crs/config"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

// commentsGitHub answers the two comment listings for acme/widgets#number:
// one review comment, and the conversation's comment unless failIssues.
func commentsGitHub(t *testing.T, number string, failIssues bool) {
	t.Helper()
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/widgets/pulls/"+number+"/comments", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"id": 11, "body": "on a line", "path": "main.go", "diff_hunk": "@@ -1 +1 @@",
		  "user": {"login": "bob"}, "created_at": "2026-01-02T00:00:00Z",
		  "url": "https://api.github.com/repos/acme/widgets/pulls/comments/11"}]`))
	})
	mux.HandleFunc("/repos/acme/widgets/issues/"+number+"/comments", func(w http.ResponseWriter, r *http.Request) {
		if failIssues {
			http.Error(w, `{"message": "Not Found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"id": 22, "body": "on the PR", "user": {"login": "carol"},
		  "created_at": "2026-01-01T00:00:00Z",
		  "url": "https://api.github.com/repos/acme/widgets/issues/comments/22"}]`))
	})
	mux.HandleFunc("/rate_limit", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"resources":{"core":{"limit":5000,"remaining":4999,"reset":0}}}`))
	})
	old := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		resp := rec.Result()
		resp.Request = r
		return resp, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
}

// A cycle that falls back to fetching a PR's comments for its section entry
// used to write the review comments alone over the cache GetPRDetails reads,
// so the conversation's comments vanished from the review view.
func TestGetCommentsKeepsTheConversationInTheCache(t *testing.T) {
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	commentsGitHub(t, "71", false)

	count, _ := getComments("acme", "widgets", 71)
	if count != 1 {
		t.Errorf("section entry counted %d comments, want the 1 review comment", count)
	}
	raw, err := db.GetPRComments(71, "widgets")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, "on a line") || !strings.Contains(raw, "on the PR") {
		t.Fatalf("cache should hold both kinds of comment, got %s", raw)
	}
	// Oldest first, as GetPRDetails writes them.
	if strings.Index(raw, "on the PR") > strings.Index(raw, "on a line") {
		t.Errorf("cache isn't oldest first: %s", raw)
	}
}

func TestGetCommentsLeavesTheCacheWhenTheConversationFails(t *testing.T) {
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	cached := `[{"id": 22, "body": "on the PR", "url": "https://api.github.com/repos/acme/widgets/issues/comments/22"}]`
	if err := db.UpsertPRComments(72, "widgets", cached); err != nil {
		t.Fatal(err)
	}
	commentsGitHub(t, "72", true)

	count, _ := getComments("acme", "widgets", 72)
	if count != 1 {
		t.Errorf("section entry counted %d comments, want the 1 review comment", count)
	}
	raw, err := db.GetPRComments(72, "widgets")
	if err != nil {
		t.Fatal(err)
	}
	if raw != cached {
		t.Errorf("cache was rewritten without the conversation: %s", raw)
	}
}

// The metadata a cycle caches carries when the PR was opened, merged and
// closed, which the review view's timeline starts and ends with.
func TestCachedMetadataCarriesTimelineTimes(t *testing.T) {
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	pr := reprocessTestPR("acme", "widgets", 73)
	pr.State = github.String("closed")
	pr.CreatedAt = &github.Timestamp{Time: time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)}
	pr.MergedAt = &github.Timestamp{Time: time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC)}
	pr.ClosedAt = pr.MergedAt
	key := PRKey{Owner: "acme", Repo: "widgets", Number: 73}
	if !buildAndCacheMetadata(db, key, pr, nil, nil, nil) {
		t.Fatal("metadata wasn't cached")
	}
	raw, err := db.GetPRMetadataCache("acme", "widgets", 73)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"created_at": "2026-01-01T09:00:00Z",
		"merged_at":  "2026-01-03T09:00:00Z",
		"closed_at":  "2026-01-03T09:00:00Z",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %s", k, got[k], v)
		}
	}
	if _, ok := got["merged_by"]; ok {
		t.Errorf("a listing's PR names no merger, yet merged_by = %v", got["merged_by"])
	}
}
