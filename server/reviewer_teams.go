package server

import (
	"crs/config"
	"crs/forge"
	"crs/git_tools"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	"github.com/google/go-github/v74/github"
)

// The review view lists a PR's reviewers with each under the teams they review
// for, as GitHub's sidebar does. Who is on which team is the server's to know,
// never a client's: the member lists come from GitHub and are kept in the
// database for git_tools.TeamMembersTTL (GetTeamMembers), which the workflow
// cycles keep warm for the PRs they list.

// ReviewerTeam is one team asked to review a PR, as the review view groups the
// PR's reviewers: where the team's review stands and which of the reviewers
// are on it.
type ReviewerTeam struct {
	// Name is the team's display name; Slug and Org name it to GitHub.
	Name string `json:"name"`
	Slug string `json:"slug"`
	Org  string `json:"org"`
	// Status is where the team's review stands: one of git_tools'
	// TeamReview* values, as the review list's required_teams has them.
	Status string `json:"status"`
	// Members are the PR's reviewers — asked for a review, or having given
	// one — who are on the team, the author left out. A reviewer on several
	// of the PR's teams is a member of each. Empty when none is, or when the
	// team's members can't be listed (a token without read:org).
	Members []string `json:"members"`
}

// reviewerTeams is every team asked to review the PR, its reviewers under the
// teams they are on, alphabetically by team. Nil when the PR has no teams,
// which clients read as "group nothing".
func reviewerTeams(owner, repo string, number int, md PRMetadata, reviews []ReviewJSON) []ReviewerTeam {
	teams, pending := prReviewTeams(owner, repo, number)
	if len(teams) == 0 {
		return nil
	}
	members := forge.ForRepo(owner, repo).TeamMembers(teams)
	statuses := git_tools.ResolveTeamReviews(git_tools.TeamReviewInput{
		Teams:       teams,
		PendingKeys: pending,
		Members:     members,
		Decisions:   reviewDecisions(reviews),
	})
	reviewers := prReviewerLogins(md)

	out := make([]ReviewerTeam, 0, len(statuses))
	for _, status := range statuses {
		team := ReviewerTeam{Name: status.Name, Slug: status.Slug, Org: status.Org, Status: status.Status, Members: []string{}}
		onTeam := members[git_tools.TeamRef{Slug: status.Slug, Org: status.Org}.Key()]
		for _, login := range reviewers {
			if slices.ContainsFunc(onTeam, func(m string) bool { return strings.EqualFold(m, login) }) {
				team.Members = append(team.Members, login)
			}
		}
		out = append(out, team)
	}
	return out
}

// prReviewTeams is every team asked to review the PR — the teams GitHub still
// asks (RequestedReviewers), and those a workflow cycle recorded
// (PRTeamReviews), which keeps a team GitHub dropped when one of its members
// reviewed — with the keys of the ones still asked. Each team is listed once,
// however its org and slug are spelled.
func prReviewTeams(owner, repo string, number int) ([]git_tools.TeamRef, map[string]bool) {
	teams := []git_tools.TeamRef{}
	seen := map[string]git_tools.TeamRef{}
	add := func(team git_tools.TeamRef) git_tools.TeamRef {
		if team.Org == "" {
			team.Org = owner
		}
		if team.Name == "" {
			team.Name = team.Slug
		}
		folded := strings.ToLower(team.Key())
		if known, ok := seen[folded]; ok {
			return known
		}
		seen[folded] = team
		teams = append(teams, team)
		return team
	}

	pending := map[string]bool{}
	requested, err := GetRequestedReviewers(owner, repo, number, false)
	if err != nil {
		slog.Warn("Error loading requested reviewers for the reviewers' teams", "pr", number, "repo", repo, "error", err)
	}
	if requested != nil {
		for _, team := range requested.Teams {
			if team == nil || team.GetSlug() == "" {
				continue
			}
			pending[add(git_tools.TeamRefOf(team, owner)).Key()] = true
		}
	}

	for _, status := range cachedTeamReviews(number, repo) {
		if status.Personal || status.Slug == "" {
			continue
		}
		add(git_tools.TeamRef{Name: status.Name, Slug: status.Slug, Org: status.Org})
	}
	return teams, pending
}

// cachedTeamReviews reads the required teams a workflow cycle resolved for the
// PR; nil when it has none, or they can't be read.
func cachedTeamReviews(number int, repo string) []git_tools.TeamReviewStatus {
	db := config.C().DB
	if db == nil {
		return nil
	}
	raw, err := db.GetPRTeamReviews(number, repo)
	if err != nil || raw == "" {
		if err != nil {
			slog.Warn("Error loading team reviews for the reviewers' teams", "pr", number, "repo", repo, "error", err)
		}
		return nil
	}
	var teams []git_tools.TeamReviewStatus
	if err := json.Unmarshal([]byte(raw), &teams); err != nil {
		slog.Warn("Error decoding cached team reviews", "pr", number, "repo", repo, "error", err)
		return nil
	}
	return teams
}

// reviewDecisions is each reviewer's standing decision, as
// git_tools.LatestReviewDecisions reads GitHub's reviews.
func reviewDecisions(reviews []ReviewJSON) map[string]string {
	gh := make([]*github.PullRequestReview, 0, len(reviews))
	for _, r := range reviews {
		gh = append(gh, &github.PullRequestReview{User: &github.User{Login: github.Ptr(r.User)}, State: github.Ptr(r.State)})
	}
	return git_tools.LatestReviewDecisions(gh)
}

// dismissedReviewers returns logins whose latest review has state DISMISSED,
// sorted case-insensitively. Used to backfill DismissedBy when PRMetadata was
// loaded from cache before that field existed.
func dismissedReviewers(reviews []ReviewJSON) []string {
	latest := make(map[string]string, len(reviews))
	for _, r := range reviews {
		if r.User != "" {
			latest[r.User] = r.State
		}
	}
	var out []string
	for user, state := range latest {
		if strings.EqualFold(state, "DISMISSED") {
			out = append(out, user)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return out
}

// prReviewerLogins is everyone the sidebar lists as a reviewer — asked for a
// review, or having given one — each once, the author left out, sorted
// without regard to case.
func prReviewerLogins(md PRMetadata) []string {
	logins := []string{}
	seen := map[string]bool{}
	for _, group := range [][]string{md.Reviewers, md.ApprovedBy, md.ChangesRequestedBy, md.CommentedBy, md.DismissedBy} {
		for _, login := range group {
			folded := strings.ToLower(login)
			if login == "" || seen[folded] || strings.EqualFold(login, md.Author) {
				continue
			}
			seen[folded] = true
			logins = append(logins, login)
		}
	}
	slices.SortFunc(logins, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return logins
}
