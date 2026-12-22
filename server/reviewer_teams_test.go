package server

import (
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

// withReviewerTeamsDB points the server at a fresh database holding the PR's
// requested reviewers, the teams a cycle resolved for it, and the members of
// each team in members (fetched just now), so nothing asks GitHub. A team
// missing from members reads as one whose members can't be listed.
func withReviewerTeamsDB(t *testing.T, repo string, number int, requested *github.Reviewers,
	resolved []git_tools.TeamReviewStatus, members map[string][]string, unreadable ...string) *database.DB {
	t.Helper()
	t.Setenv("CRS_GITHUB_TOKEN", "test-token")
	db := setupTestDB(t)
	prev := config.C()
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(prev) })

	if requested != nil {
		j, _ := json.Marshal(requested)
		if err := db.UpsertRequestedReviewers(number, repo, string(j)); err != nil {
			t.Fatal(err)
		}
	}
	if resolved != nil {
		j, _ := json.Marshal(resolved)
		if err := db.UpsertPRTeamReviews(number, repo, string(j), ""); err != nil {
			t.Fatal(err)
		}
	}
	for key, logins := range members {
		org, slug := splitTeamKey(t, key)
		if err := db.UpsertTeamMembers(org, slug, logins, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// A team whose members can't be listed: GetTeamMembers remembers the
	// failure instead of asking GitHub again.
	for _, key := range unreadable {
		git_tools.GlobalCache.Set("team_members_failed:"+key, true, time.Minute)
		t.Cleanup(func() { git_tools.GlobalCache.Delete("team_members_failed:" + key) })
	}
	return db
}

func splitTeamKey(t *testing.T, key string) (string, string) {
	t.Helper()
	org, slug, ok := strings.Cut(key, "/")
	if !ok {
		t.Fatalf("bad team key %q", key)
	}
	return org, slug
}

func requestedTeam(org, slug, name string) *github.Team {
	return &github.Team{
		Name:    github.Ptr(name),
		Slug:    github.Ptr(slug),
		HTMLURL: github.Ptr("https://github.com/orgs/" + org + "/teams/" + slug),
	}
}

func TestReviewerTeamsNestsEachReviewerUnderEveryTeamTheyAreOn(t *testing.T) {
	withReviewerTeamsDB(t, "widgets", 7,
		&github.Reviewers{
			Users: []*github.User{{Login: github.Ptr("bob")}, {Login: github.Ptr("dave")}},
			Teams: []*github.Team{requestedTeam("acme", "frontend", "Frontend"), requestedTeam("acme", "secret", "Secret")},
		},
		// A cycle resolved Platform before GitHub dropped it from the
		// requested teams, when one of its members approved. It spells the
		// org differently, and lists Frontend again.
		[]git_tools.TeamReviewStatus{
			{Name: "Platform", Slug: "platform", Org: "acme", Status: git_tools.TeamReviewApproved},
			{Name: "Frontend", Slug: "frontend", Org: "ACME", Status: git_tools.TeamReviewPending},
			{Name: "me", Personal: true, Mine: true, Status: git_tools.TeamReviewPending},
		},
		map[string][]string{
			"acme/frontend": {"bob", "erin", "zed"},
			"acme/platform": {"alice", "BOB"},
		},
		"acme/secret",
	)

	md := PRMetadata{
		Author:      "erin",
		Reviewers:   []string{"bob", "dave"},
		ApprovedBy:  []string{"alice"},
		CommentedBy: []string{"carol", "erin"},
	}
	reviews := []ReviewJSON{
		{User: "alice", State: "APPROVED"},
		{User: "carol", State: "COMMENTED"},
		{User: "erin", State: "COMMENTED"},
	}

	got := reviewerTeams("acme", "widgets", 7, md, reviews)
	want := []ReviewerTeam{
		// Still asked: bob is on it; the author and a member who isn't a
		// reviewer are left out.
		{Name: "Frontend", Slug: "frontend", Org: "acme", Status: git_tools.TeamReviewPending, Members: []string{"bob"}},
		// Dropped by GitHub, kept by the cycle: bob again, matched whatever
		// the case of the login on the team.
		{Name: "Platform", Slug: "platform", Org: "acme", Status: git_tools.TeamReviewApproved, Members: []string{"alice", "bob"}},
		// Members unreadable: listed, with nobody under it.
		{Name: "Secret", Slug: "secret", Org: "acme", Status: git_tools.TeamReviewPending, Members: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reviewerTeams =\n %+v\nwant\n %+v", got, want)
	}
}

func TestReviewerTeamsStatusFollowsTheReviewsServed(t *testing.T) {
	// A member's approval since the cycle last resolved the team shows at
	// once, and a later dismissal takes it back.
	withReviewerTeamsDB(t, "widgets", 8,
		&github.Reviewers{},
		[]git_tools.TeamReviewStatus{{Name: "Frontend", Slug: "frontend", Org: "acme", Status: git_tools.TeamReviewReviewed}},
		map[string][]string{"acme/frontend": {"alice"}},
	)
	md := PRMetadata{Author: "erin", ApprovedBy: []string{"alice"}}

	got := reviewerTeams("acme", "widgets", 8, md, []ReviewJSON{{User: "alice", State: "APPROVED"}})
	if len(got) != 1 || got[0].Status != git_tools.TeamReviewApproved || !reflect.DeepEqual(got[0].Members, []string{"alice"}) {
		t.Errorf("after an approval: %+v", got)
	}

	got = reviewerTeams("acme", "widgets", 8, PRMetadata{Author: "erin", DismissedBy: []string{"alice"}},
		[]ReviewJSON{{User: "alice", State: "APPROVED"}, {User: "alice", State: "DISMISSED"}})
	if len(got) != 1 || got[0].Status != git_tools.TeamReviewPending || !reflect.DeepEqual(got[0].Members, []string{"alice"}) {
		t.Errorf("after a dismissal: %+v", got)
	}
}

func TestReviewerTeamsIsNilWithoutTeams(t *testing.T) {
	withReviewerTeamsDB(t, "widgets", 9,
		&github.Reviewers{Users: []*github.User{{Login: github.Ptr("bob")}}},
		[]git_tools.TeamReviewStatus{{Name: "me", Personal: true, Mine: true, Status: git_tools.TeamReviewPending}},
		nil,
	)
	if got := reviewerTeams("acme", "widgets", 9, PRMetadata{Reviewers: []string{"bob"}}, nil); got != nil {
		t.Errorf("reviewerTeams = %+v, want nil", got)
	}
}

func TestPopulateServesReviewerTeams(t *testing.T) {
	withReviewerTeamsDB(t, "widgets", 10,
		&github.Reviewers{
			Users: []*github.User{{Login: github.Ptr("bob")}},
			Teams: []*github.Team{requestedTeam("acme", "frontend", "Frontend")},
		},
		nil,
		map[string][]string{"acme/frontend": {"bob"}},
	)
	details := &PRDetails{Metadata: PRMetadata{Number: 10, Author: "erin", Reviewers: []string{"bob"}, RequestedTeams: []string{"Frontend"}}}

	var payload PRPayload
	payload.populate(details, "", "acme", "widgets", 10)

	j, err := json.Marshal(payload.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	var served struct {
		ReviewerTeams []ReviewerTeam `json:"reviewer_teams"`
	}
	if err := json.Unmarshal(j, &served); err != nil {
		t.Fatal(err)
	}
	want := []ReviewerTeam{{Name: "Frontend", Slug: "frontend", Org: "acme", Status: git_tools.TeamReviewPending, Members: []string{"bob"}}}
	if !reflect.DeepEqual(served.ReviewerTeams, want) {
		t.Errorf("reviewer_teams = %+v, want %+v", served.ReviewerTeams, want)
	}
}

func TestPopulateBackfillsDismissedReviewersFromReviews(t *testing.T) {
	withReviewerTeamsDB(t, "widgets", 11,
		&github.Reviewers{},
		[]git_tools.TeamReviewStatus{{Name: "Platform", Slug: "platform", Org: "acme", Status: git_tools.TeamReviewReviewed}},
		map[string][]string{"acme/platform": {"alice"}},
	)
	// Metadata loaded from cache before dismissed_by existed has DismissedBy
	// empty; populate derives it from Reviews so the team turns pending and
	// lists the dismissed reviewer.
	details := &PRDetails{
		Metadata: PRMetadata{Number: 11, Author: "erin"},
		Reviews:  []ReviewJSON{{User: "alice", State: "DISMISSED"}},
	}

	var payload PRPayload
	payload.populate(details, "", "acme", "widgets", 11)

	if !reflect.DeepEqual(payload.Metadata.DismissedBy, []string{"alice"}) {
		t.Errorf("DismissedBy = %v, want [alice]", payload.Metadata.DismissedBy)
	}
	want := []ReviewerTeam{{Name: "Platform", Slug: "platform", Org: "acme", Status: git_tools.TeamReviewPending, Members: []string{"alice"}}}
	if !reflect.DeepEqual(payload.Metadata.ReviewerTeams, want) {
		t.Errorf("ReviewerTeams = %+v, want %+v", payload.Metadata.ReviewerTeams, want)
	}
}

func TestPRReviewerLogins(t *testing.T) {
	md := PRMetadata{
		Author:             "Erin",
		Reviewers:          []string{"zed", "Bob"},
		ApprovedBy:         []string{"alice", "erin"},
		ChangesRequestedBy: []string{"carol"},
		CommentedBy:        []string{"bob", ""},
		DismissedBy:        []string{"dave"},
	}
	want := []string{"alice", "Bob", "carol", "dave", "zed"}
	if got := prReviewerLogins(md); !reflect.DeepEqual(got, want) {
		t.Errorf("prReviewerLogins = %v, want %v", got, want)
	}
}
