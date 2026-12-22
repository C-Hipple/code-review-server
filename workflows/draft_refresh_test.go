package workflows

import (
	"crs/config"
	"crs/database"
	"crs/forge"
	"crs/git_tools"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

func TestWhichOpenPRsEveryCycleRefreshes(t *testing.T) {
	key := whKey(1)
	updated := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// The draft's reviews were fetched as of its last update.
	upToDate := func(t *testing.T, db *database.DB, _ *github.PullRequest) {
		must(t, db.UpsertPRTeamReviews(key.Number, key.Repo, "[]", "2026-12-01T09:00:00Z"))
	}

	for _, tc := range []struct {
		name  string
		setUp func(t *testing.T, db *database.DB, pr *github.PullRequest)
		want  bool
	}{
		{"a draft nothing has happened to", upToDate, false},
		{"a PR that is ready for review", func(t *testing.T, db *database.DB, pr *github.PullRequest) {
			upToDate(t, db, pr)
			pr.Draft = github.Ptr(false)
		}, true},
		{"a draft updated since", func(t *testing.T, db *database.DB, pr *github.PullRequest) {
			upToDate(t, db, pr)
			pr.UpdatedAt = &github.Timestamp{Time: updated.Add(time.Second)}
		}, true},
		{"a draft whose reviews were never fetched", func(*testing.T, *database.DB, *github.PullRequest) {}, true},
		{"a draft whose teams were worked out from cached reviews", func(t *testing.T, db *database.DB, _ *github.PullRequest) {
			must(t, db.UpsertPRTeamReviews(key.Number, key.Repo, "[]", ""))
		}, true},
		{"a draft that doesn't say when it was updated", func(t *testing.T, db *database.DB, pr *github.PullRequest) {
			must(t, db.UpsertPRTeamReviews(key.Number, key.Repo, "[]", ""))
			pr.UpdatedAt = nil
		}, true},
		{"a draft in a section", func(t *testing.T, db *database.DB, pr *github.PullRequest) {
			upToDate(t, db, pr)
			trackItem(t, db, key)
		}, true},
		{"a pinned draft", func(t *testing.T, db *database.DB, pr *github.PullRequest) {
			upToDate(t, db, pr)
			must(t, db.PinPR(key.Owner, key.Repo, key.Number))
		}, true},
		{"a draft whose repository webhooks cover", func(t *testing.T, db *database.DB, pr *github.PullRequest) {
			upToDate(t, db, pr)
			cfg := config.C()
			cfg.Webhooks = config.WebhookSettings{ListenAddress: "127.0.0.1:0", Secret: whSecret, Repos: []string{"acme/*"}}
			config.SetC(cfg)
		}, true},
		{"a closed PR", func(_ *testing.T, _ *database.DB, pr *github.PullRequest) {
			pr.Draft, pr.State = github.Ptr(false), github.Ptr("closed")
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := warmTestDB(t)
			config.SetC(config.Config{DB: db})
			t.Cleanup(func() { config.SetC(config.Config{}) })
			pr := whPR(key.Number, "head1")
			pr.Draft, pr.UpdatedAt = github.Ptr(true), &github.Timestamp{Time: updated}
			tc.setUp(t, db, pr)

			reqs := map[PRKey]AuxDataRequirement{key: {CIStatus: true}}
			applyOpenPRRequirements(db, map[PRKey]*github.PullRequest{key: pr}, reqs)

			want := AuxDataRequirement{CIStatus: true, Reviews: tc.want, Teams: tc.want}
			if reqs[key] != want {
				t.Errorf("asks for %+v, want %+v", reqs[key], want)
			}
		})
	}
}

// Two PRs, one of them a draft no section lists: after the cycle that first sees
// them, only the other is asked about every time.
func TestCyclesAskAboutADraftOffTheDashboardOnlyWhenItChanges(t *testing.T) {
	db := warmTestDB(t)
	config.SetC(config.Config{
		DB: db, GithubUsername: "me", Repos: []string{"acme/widgets"}, SleepDuration: 10 * time.Minute,
		RawWorkflows: []config.RawWorkflow{{
			WorkflowType: "SyncReviewRequestsWorkflow", Name: "ready", SectionTitle: "Ready", Filters: []string{"FilterNotDraft"},
		}},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	cfg := config.C()

	var draftUpdated atomic.Value
	draftUpdated.Store("2026-12-01T09:00:00Z")
	var reviewsFail atomic.Bool
	mux := http.NewServeMux()
	reply := func(pattern string, body func(r *http.Request) string) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(body(r)))
		})
	}
	reply("/repos/acme/widgets/pulls", func(*http.Request) string {
		pr := func(number int, draft bool, updated string) string {
			return fmt.Sprintf(`{
			  "number": %[1]d, "title": "Add widgets", "state": "open", "draft": %[2]t, "updated_at": %[3]q,
			  "user": {"login": "author"}, "html_url": "https://github.com/acme/widgets/pull/%[1]d",
			  "head": {"sha": "head%[1]d", "ref": "feature", "label": "acme:feature", "repo": {"name": "widgets"}},
			  "base": {"sha": "base-sha", "ref": "main", "repo": {"name": "widgets", "full_name": "acme/widgets", "owner": {"login": "acme"}}}
			}`, number, draft, updated)
		}
		return "[" + pr(1, false, "2026-12-01T09:00:00Z") + "," + pr(2, true, draftUpdated.Load().(string)) + "]"
	})
	reply("/repos/acme/widgets/pulls/{number}", func(*http.Request) string { return "diff --git a/w.go b/w.go\n+widget\n" })
	reply("/repos/acme/widgets/issues/{number}/events", func(*http.Request) string { return "[]" })
	mux.HandleFunc("/repos/acme/widgets/pulls/{number}/reviews", func(w http.ResponseWriter, _ *http.Request) {
		if reviewsFail.Load() {
			http.Error(w, "{}", http.StatusBadGateway)
			return
		}
		w.Write([]byte("[]"))
	})
	requested := serveGitHub(t, mux)
	ms := NewManagerService(MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, ""), false, cfg.SleepDuration)

	const readyReviews, draftReviews = "/repos/acme/widgets/pulls/1/reviews", "/repos/acme/widgets/pulls/2/reviews"
	cycle := func(when string, wantDraft bool) {
		t.Helper()
		runCycle(ms)
		got := requested()
		if !slices.Contains(got, readyReviews) {
			t.Errorf("%s: the PR on the dashboard wasn't asked about: %v", when, got)
		}
		if slices.Contains(got, draftReviews) != wantDraft {
			t.Errorf("%s: asked for the draft's reviews = %v, want %v (%v)", when, !wantDraft, wantDraft, got)
		}
		if !wantDraft && slices.ContainsFunc(got, func(path string) bool {
			return strings.Contains(path, "/2") || strings.Contains(path, "head2")
		}) {
			t.Errorf("%s: still asked about the draft: %v", when, got)
		}
	}

	reviewsFail.Store(true)
	cycle("first sight", true)
	reviewsFail.Store(false)
	cycle("after its reviews couldn't be fetched", true)
	cycle("with nothing new", false)
	draftUpdated.Store("2026-12-01T10:00:00Z")
	cycle("after an update", true)
	cycle("with nothing new since that", false)
}

// A fetch that doesn't get a PR's reviews leaves standing what the cached ones
// say of it.
func TestApprovalsSurviveAFetchWithoutTheReviews(t *testing.T) {
	db := warmTestDB(t)
	config.SetC(config.Config{DB: db, GithubUsername: "me"})
	t.Cleanup(func() { config.SetC(config.Config{}) })
	mux := http.NewServeMux()
	mux.HandleFunc("/orgs/acme/teams/platform/members", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"login": "bob"}]`))
	})
	serveGitHub(t, mux) // the reviews are a 404

	key := whKey(1)
	if err := cacheReviews(db, key, []*github.PullRequestReview{{
		User: &github.User{Login: github.Ptr("bob")}, State: github.Ptr("APPROVED"),
		SubmittedAt: &github.Timestamp{Time: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPRTeamReviews(key.Number, key.Repo,
		`[{"name": "Platform", "slug": "platform", "org": "acme", "status": "approved"}]`, "2026-12-01T09:00:00Z"); err != nil {
		t.Fatal(err)
	}
	pr := whPR(1, "head1")
	pr.UpdatedAt = &github.Timestamp{Time: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}

	for _, tc := range []struct {
		name     string
		req      AuxDataRequirement
		wantAsOf string
	}{
		{"not asked for", AuxDataRequirement{CIStatus: true}, "2026-12-01T09:00:00Z"},
		{"refused", AuxDataRequirement{Reviews: true, Teams: true}, ""},
	} {
		fetchAuxDataForPR(forge.Default(), &apiCallCounter{}, "test-workflow", key, tc.req, pr)

		approvedBy, _ := json.Marshal(cachedMetadataOf(t, db, key)["approved_by"])
		if string(approvedBy) != `["bob"]` {
			t.Errorf("reviews %s: the metadata says approved by %s", tc.name, approvedBy)
		}
		if teams, _ := loadCachedTeamReviews(key); len(teams) != 1 || teams[0].Status != git_tools.TeamReviewApproved {
			t.Errorf("reviews %s: teams = %+v, want Platform's approval", tc.name, teams)
		}
		if asOf, err := db.GetPRTeamReviewsAsOf(key.Number, key.Repo); err != nil || asOf != tc.wantAsOf {
			t.Errorf("reviews %s: fetched as of %q (%v), want %q", tc.name, asOf, err, tc.wantAsOf)
		}
	}
}
