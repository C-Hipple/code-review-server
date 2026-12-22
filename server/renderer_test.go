package server

import (
	"crs/ai"
	"crs/config"
	"crs/database"
	"crs/git_tools"
	"crs/utils"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v74/github"
)

func TestFormatComment(t *testing.T) {
	tests := []struct {
		name     string
		comment  *github.PullRequestComment
		expected string
	}{
		{
			name: "basic comment",
			comment: &github.PullRequestComment{
				User: &github.User{
					Login: github.String("testuser"),
				},
				Body: github.String("This is a test comment"),
			},
			expected: "Reviewed By: testuser\nThis is a test comment\n------------------\n",
		},
		{
			name: "comment with newlines",
			comment: &github.PullRequestComment{
				User: &github.User{
					Login: github.String("reviewer"),
				},
				Body: github.String("Line 1\nLine 2\nLine 3"),
			},
			expected: "Reviewed By: reviewer\nLine 1\nLine 2\nLine 3\n------------------\n",
		},
		{
			name: "empty comment body",
			comment: &github.PullRequestComment{
				User: &github.User{
					Login: github.String("user"),
				},
				Body: github.String(""),
			},
			expected: "Reviewed By: user\n\n------------------\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := formatComment(&GitHubPRComment{tt.comment})
			if result != tt.expected {
				t.Errorf("formatComment() = %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestBuildCommentTreesFromList(t *testing.T) {
	tests := []struct {
		name     string
		comments []*github.PullRequestComment
		expected int // number of trees
	}{
		{
			name: "single root comment",
			comments: []*github.PullRequestComment{
				{
					ID:   github.Int64(1),
					User: &github.User{Login: github.String("user1")},
					Body: github.String("root comment"),
				},
			},
			expected: 1,
		},
		{
			name: "comment with reply",
			comments: []*github.PullRequestComment{
				{
					ID:   github.Int64(1),
					User: &github.User{Login: github.String("user1")},
					Body: github.String("root comment"),
				},
				{
					ID:        github.Int64(2),
					InReplyTo: github.Int64(1),
					User:      &github.User{Login: github.String("user2")},
					Body:      github.String("reply"),
				},
			},
			expected: 1, // Should be grouped into one tree
		},
		{
			name: "multiple root comments",
			comments: []*github.PullRequestComment{
				{
					ID:   github.Int64(1),
					User: &github.User{Login: github.String("user1")},
					Body: github.String("comment 1"),
				},
				{
					ID:   github.Int64(2),
					User: &github.User{Login: github.String("user2")},
					Body: github.String("comment 2"),
				},
			},
			expected: 2,
		},
		{
			name: "nested replies",
			comments: []*github.PullRequestComment{
				{
					ID:   github.Int64(1),
					User: &github.User{Login: github.String("user1")},
					Body: github.String("root"),
				},
				{
					ID:        github.Int64(2),
					InReplyTo: github.Int64(1),
					User:      &github.User{Login: github.String("user2")},
					Body:      github.String("reply 1"),
				},
				{
					ID:        github.Int64(3),
					InReplyTo: github.Int64(2),
					User:      &github.User{Login: github.String("user1")},
					Body:      github.String("reply 2"),
				},
			},
			expected: 2, // Root + direct reply in one tree, nested reply becomes orphaned
		},
		{
			name: "orphaned reply",
			comments: []*github.PullRequestComment{
				{
					ID:        github.Int64(2),
					InReplyTo: github.Int64(999), // Parent not in list
					User:      &github.User{Login: github.String("user1")},
					Body:      github.String("orphaned"),
				},
			},
			expected: 1, // Should still create a tree for orphaned comment
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := buildCommentTreesFromList(convertToPRComments(tt.comments))
			if len(result) != tt.expected {
				t.Errorf("buildCommentTreesFromList() returned %d trees, want %d", len(result), tt.expected)
			}

			// Verify all comments are included
			totalComments := 0
			for _, tree := range result {
				totalComments += len(tree)
			}
			if totalComments != len(tt.comments) {
				t.Errorf("buildCommentTreesFromList() lost comments: got %d total, want %d", totalComments, len(tt.comments))
			}
		})
	}
}

func TestTreeAuthorsFromList(t *testing.T) {
	tests := []struct {
		name     string
		tree     []*github.PullRequestComment
		expected string
	}{
		{
			name: "single author",
			tree: []*github.PullRequestComment{
				{
					User: &github.User{Login: github.String("user1")},
				},
			},
			expected: "user1",
		},
		{
			name: "multiple unique authors",
			tree: []*github.PullRequestComment{
				{
					User: &github.User{Login: github.String("user1")},
				},
				{
					User: &github.User{Login: github.String("user2")},
				},
				{
					User: &github.User{Login: github.String("user3")},
				},
			},
			expected: "user1|user2|user3",
		},
		{
			name: "duplicate authors",
			tree: []*github.PullRequestComment{
				{
					User: &github.User{Login: github.String("user1")},
				},
				{
					User: &github.User{Login: github.String("user2")},
				},
				{
					User: &github.User{Login: github.String("user1")},
				},
			},
			expected: "user1|user2", // Should deduplicate
		},
		{
			name:     "empty tree",
			tree:     []*github.PullRequestComment{},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := treeAuthorsFromList(convertToPRComments(tt.tree))
			if result != tt.expected {
				t.Errorf("treeAuthorsFromList() = %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestEscapeBody(t *testing.T) {
	tests := []struct {
		name     string
		body     *string
		expected string
	}{
		{
			name:     "nil body",
			body:     nil,
			expected: "",
		},
		{
			name:     "empty body",
			body:     github.String(""),
			expected: "",
		},
		{
			name:     "simple text",
			body:     github.String("Simple comment"),
			expected: "Simple comment",
		},
		{
			name:     "text with asterisk",
			body:     github.String("* This is a bullet point"),
			expected: "- This is a bullet point",
		},
		{
			name:     "multiple lines",
			body:     github.String("Line 1\nLine 2\nLine 3"),
			expected: "Line 1\nLine 2\nLine 3",
		},
		{
			name:     "lines with asterisks",
			body:     github.String("* Point 1\n* Point 2\nNormal text"),
			expected: "- Point 1\n- Point 2\nNormal text",
		},
		{
			name:     "text with trailing empty lines",
			body:     github.String("Content\n\n\n"),
			expected: "Content",
		},
		{
			name:     "only asterisk",
			body:     github.String("*"),
			expected: "-",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := escapeBody(tt.body)
			if result != tt.expected {
				t.Errorf("escapeBody() = %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestCleanLines(t *testing.T) {
	tests := []struct {
		name     string
		lines    []string
		expected string
	}{
		{
			name:     "simple lines",
			lines:    []string{"line1", "line2", "line3"},
			expected: "line1\nline2\nline3",
		},
		{
			name:     "lines with asterisks",
			lines:    []string{"* bullet1", "* bullet2", "normal"},
			expected: "- bullet1\n- bullet2\nnormal",
		},
		{
			name:     "lines with nested newlines",
			lines:    []string{"line1\nline1b", "line2"},
			expected: "line1\nline1b\nline2",
		},
		{
			name:     "trailing empty lines removed",
			lines:    []string{"content", "", "  ", ""},
			expected: "content",
		},
		{
			name:     "empty input",
			lines:    []string{},
			expected: "",
		},
		{
			name:     "only empty lines",
			lines:    []string{"", "  ", "\t"},
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := cleanLines(&tt.lines)
			if result != tt.expected {
				t.Errorf("cleanLines() = %q, want %q", result, tt.expected)
			}
		})
	}
}

func TestCleanEmptyEndingLines(t *testing.T) {
	tests := []struct {
		name     string
		lines    []string
		expected int // expected length after cleaning
	}{
		{
			name:     "no trailing empty lines",
			lines:    []string{"line1", "line2", "line3"},
			expected: 3,
		},
		{
			name:     "trailing empty lines",
			lines:    []string{"line1", "line2", "", ""},
			expected: 2,
		},
		{
			name:     "trailing whitespace lines",
			lines:    []string{"line1", "  ", "\t", ""},
			expected: 1,
		},
		{
			name:     "all empty lines",
			lines:    []string{"", "  ", "\t"},
			expected: 0,
		},
		{
			name:     "empty slice",
			lines:    []string{},
			expected: 0,
		},
		{
			name:     "empty lines in middle",
			lines:    []string{"line1", "", "line2", ""},
			expected: 3, // Should keep middle empty line, remove trailing
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := cleanEmptyEndingLines(&tt.lines)
			if len(result) != tt.expected {
				t.Errorf("cleanEmptyEndingLines() returned length %d, want %d", len(result), tt.expected)
			}

			// Verify no trailing empty/whitespace lines (only check from the end)
			if len(result) > 0 {
				for i := len(result) - 1; i >= 0; i-- {
					if strings.TrimSpace(result[i]) != "" {
						break // Found non-empty line, rest should be empty
					}
					if i == 0 {
						t.Errorf("cleanEmptyEndingLines() left all empty lines")
					}
				}
			}
		})
	}
}

func TestRenderPullRequest(t *testing.T) {
	diff := "diff --git a/file.txt b/file.txt\n@@ -1,1 +1,2 @@\n+new line\n"
	comments := []*github.PullRequestComment{
		{
			User: &github.User{Login: github.String("user1")},
			Body: github.String("Comment 1"),
		},
		{
			User: &github.User{Login: github.String("user2")},
			Body: github.String("Comment 2"),
		},
	}

	result := renderPullRequest(diff, convertToPRComments(comments))

	// Should contain the diff
	if !strings.Contains(result, diff) {
		t.Error("renderPullRequest() should contain the diff")
	}

	// Should contain both comments
	if !strings.Contains(result, "Reviewed By: user1") {
		t.Error("renderPullRequest() should contain first comment")
	}
	if !strings.Contains(result, "Reviewed By: user2") {
		t.Error("renderPullRequest() should contain second comment")
	}

	// Should have separator lines
	if !strings.Contains(result, "------------------") {
		t.Error("renderPullRequest() should contain separator lines")
	}
}

func TestBuildCommentTreesFromList_Complex(t *testing.T) {
	// Test a more complex scenario with multiple trees and nested replies
	comments := []*github.PullRequestComment{
		// Tree 1: Root comment with one reply
		{
			ID:   github.Int64(1),
			User: &github.User{Login: github.String("alice")},
			Body: github.String("First comment"),
		},
		{
			ID:        github.Int64(2),
			InReplyTo: github.Int64(1),
			User:      &github.User{Login: github.String("bob")},
			Body:      github.String("Reply to first"),
		},
		// Tree 2: Another root comment
		{
			ID:   github.Int64(3),
			User: &github.User{Login: github.String("charlie")},
			Body: github.String("Second comment"),
		},
		// Tree 3: Root with nested replies
		{
			ID:   github.Int64(4),
			User: &github.User{Login: github.String("dave")},
			Body: github.String("Third comment"),
		},
		{
			ID:        github.Int64(5),
			InReplyTo: github.Int64(4),
			User:      &github.User{Login: github.String("eve")},
			Body:      github.String("Reply to third"),
		},
		{
			ID:        github.Int64(6),
			InReplyTo: github.Int64(5),
			User:      &github.User{Login: github.String("dave")},
			Body:      github.String("Reply to reply"),
		},
	}

	trees := buildCommentTreesFromList(convertToPRComments(comments))

	// Should have at least 3 trees (may be more due to nested replies being orphaned)
	if len(trees) < 3 {
		t.Errorf("Expected at least 3 trees, got %d", len(trees))
	}

	// Find trees by their root comment IDs
	tree1Found := false
	tree2Found := false
	tree3Found := false

	for _, tree := range trees {
		if len(tree) > 0 {
			rootID := tree[0].GetID()
			if rootID == "1" {
				tree1Found = true
				// Tree 1 should have at least 2 comments (root + direct reply)
				if len(tree) < 2 {
					t.Errorf("Tree 1 should have at least 2 comments, got %d", len(tree))
				}
			} else if rootID == "3" {
				tree2Found = true
				// Tree 2 should have 1 comment
				if len(tree) != 1 {
					t.Errorf("Tree 2 should have 1 comment, got %d", len(tree))
				}
			} else if rootID == "4" {
				tree3Found = true
				// Tree 3 should have at least 2 comments (root + direct reply, nested reply may be separate)
				if len(tree) < 2 {
					t.Errorf("Tree 3 should have at least 2 comments, got %d", len(tree))
				}
			}
		}
	}

	if !tree1Found {
		t.Error("Tree 1 (root comment 1) not found")
	}
	if !tree2Found {
		t.Error("Tree 2 (root comment 3) not found")
	}
	if !tree3Found {
		t.Error("Tree 3 (root comment 4) not found")
	}

	// Verify all comments are accounted for
	total := 0
	for _, tree := range trees {
		total += len(tree)
	}
	if total != len(comments) {
		t.Errorf("Total comments in trees (%d) doesn't match input (%d)", total, len(comments))
	}
}

func TestSplitComments(t *testing.T) {
	// Root is outdated
	root := &github.PullRequestComment{
		ID:               github.Int64(1),
		User:             &github.User{Login: github.String("user1")},
		Body:             github.String("outdated root"),
		Position:         nil, // Outdated
		OriginalPosition: github.Int(10),
		Line:             nil,
		OriginalLine:     github.Int(10),
	}
	// Reply to outdated root (not explicitly outdated itself, but should inherit)
	reply := &github.PullRequestComment{
		ID:        github.Int64(2),
		InReplyTo: github.Int64(1),
		User:      &github.User{Login: github.String("user2")},
		Body:      github.String("reply to outdated"),
		Position:  github.Int(15),
		Line:      github.Int(15),
	}
	// Another root, not outdated
	activeRoot := &github.PullRequestComment{
		ID:       github.Int64(3),
		User:     &github.User{Login: github.String("user3")},
		Body:     github.String("active root"),
		Position: github.Int(20),
		Line:     github.Int(20),
	}

	comments := convertToPRComments([]*github.PullRequestComment{root, reply, activeRoot})
	active, outdated := splitComments(comments, nil)

	if len(outdated) != 2 {
		t.Errorf("Expected 2 outdated comments, got %d", len(outdated))
	}
	if len(active) != 1 {
		t.Errorf("Expected 1 active comment, got %d", len(active))
	}

	// Verify reply (ID 2) is in outdated list
	foundReply := false
	for _, c := range outdated {
		if c.ID == "2" {
			foundReply = true
			if !c.Outdated {
				t.Errorf("Reply (ID 2) should be marked as outdated")
			}
		}
	}
	if !foundReply {
		t.Errorf("Reply (ID 2) not found in outdated list")
	}

	// Verify activeRoot (ID 3) is in active list
	foundActive := false
	for _, c := range active {
		if c.ID == "3" {
			foundActive = true
		}
	}
	if !foundActive {
		t.Errorf("Active root (ID 3) not found in active list")
	}
}

func TestSplitCommentsAppliesReviewThreadState(t *testing.T) {
	root := &github.PullRequestComment{
		ID:                  github.Int64(1),
		PullRequestReviewID: github.Int64(900),
		User:                &github.User{Login: github.String("alice")},
		Body:                github.String("please rename this"),
		Position:            github.Int(5),
		Line:                github.Int(5),
		HTMLURL:             github.String("https://github.com/o/r/pull/1#discussion_r1"),
	}
	reply := &github.PullRequestComment{
		ID:        github.Int64(2),
		InReplyTo: github.Int64(1),
		User:      &github.User{Login: github.String("bob")},
		Body:      github.String("done"),
		Position:  github.Int(5),
		Line:      github.Int(5),
	}
	// Position-wise this looks live, but GitHub says the thread is outdated —
	// GitHub's judgement should win and move it to the outdated bucket.
	staleRoot := &github.PullRequestComment{
		ID:       github.Int64(3),
		User:     &github.User{Login: github.String("alice")},
		Body:     github.String("stale"),
		Position: github.Int(9),
		Line:     github.Int(9),
	}

	threads := []git_tools.ReviewThread{
		{ID: "T1", IsResolved: true, ResolvedBy: "alice", CommentIDs: []int64{1, 2}},
		{ID: "T2", IsResolved: false, IsOutdated: true, CommentIDs: []int64{3}},
	}

	comments := convertToPRComments([]*github.PullRequestComment{root, reply, staleRoot})
	active, outdated := splitComments(comments, threads)

	byID := map[string]CommentJSON{}
	for _, c := range append(append([]CommentJSON{}, active...), outdated...) {
		byID[c.ID] = c
	}

	if got := byID["1"]; !got.Resolved || got.ResolvedBy != "alice" || got.ThreadID != "T1" {
		t.Errorf("comment 1 = %+v, want resolved by alice in thread T1", got)
	}
	if got := byID["1"].ReviewID; got != 900 {
		t.Errorf("comment 1 review_id = %d, want 900", got)
	}
	if got := byID["1"].HTMLURL; got != "https://github.com/o/r/pull/1#discussion_r1" {
		t.Errorf("comment 1 html_url = %q, want the GitHub URL", got)
	}
	// Replies inherit resolution because GraphQL lists them in the same thread.
	if got := byID["2"]; !got.Resolved || got.ThreadID != "T1" {
		t.Errorf("reply 2 = %+v, want resolved in thread T1", got)
	}
	if got := byID["3"]; got.Resolved {
		t.Errorf("comment 3 = %+v, want unresolved", got)
	}

	outdatedIDs := map[string]bool{}
	for _, c := range outdated {
		outdatedIDs[c.ID] = true
	}
	if !outdatedIDs["3"] {
		t.Errorf("comment 3 should be outdated because GitHub marked its thread outdated")
	}
	if outdatedIDs["1"] || outdatedIDs["2"] {
		t.Errorf("thread T1 is not outdated, but %v landed in the outdated bucket", outdatedIDs)
	}
}

func TestSortEntries(t *testing.T) {
	now := time.Now()
	makeEntries := func() []sectionEntry {
		mk := func(id int64, title string, createdAt time.Time, status string) sectionEntry {
			return sectionEntry{
				item:   &database.Item{ID: id, Title: title, CreatedAt: createdAt},
				review: ReviewItem{Title: title, Status: status, CreatedAt: createdAt},
			}
		}
		return []sectionEntry{
			mk(1, "middle", now.Add(-1*time.Hour), "TODO"),
			mk(2, "oldest", now.Add(-2*time.Hour), "TODO"),
			mk(3, "newest", now, "TODO"),
		}
	}
	titles := func(entries []sectionEntry) [3]string {
		return [3]string{entries[0].item.Title, entries[1].item.Title, entries[2].item.Title}
	}

	t.Run("newest_first", func(t *testing.T) {
		entries := makeEntries()
		sortEntries(entries, SortNewestFirst, true)
		if titles(entries) != [3]string{"newest", "middle", "oldest"} {
			t.Errorf("newest_first: got order %v", titles(entries))
		}
	})

	t.Run("oldest_first", func(t *testing.T) {
		entries := makeEntries()
		sortEntries(entries, SortOldestFirst, true)
		if titles(entries) != [3]string{"oldest", "middle", "newest"} {
			t.Errorf("oldest_first: got order %v", titles(entries))
		}
	})

	t.Run("unknown configured sort preserves order", func(t *testing.T) {
		entries := makeEntries()
		sortEntries(entries, "unknown", true)
		if titles(entries) != [3]string{"middle", "oldest", "newest"} {
			t.Errorf("unknown sort should preserve order, got %v", titles(entries))
		}
	})

	t.Run("unconfigured uses canonical review ordering", func(t *testing.T) {
		entries := makeEntries()
		sortEntries(entries, "", false)
		// reviewItemLess: same status, so most recently created first.
		if titles(entries) != [3]string{"newest", "middle", "oldest"} {
			t.Errorf("default sort should order newest first, got %v", titles(entries))
		}
	})
}

func TestPrStatusOrder(t *testing.T) {
	tests := []struct {
		name     string
		item     ReviewItem
		expected int
	}{
		{"open PR", ReviewItem{Status: "TODO"}, 0},
		{"draft PR", ReviewItem{Status: "WAITING"}, 1},
		{"merged PR", ReviewItem{Status: "DONE", Tags: "repo,merged"}, 2},
		{"closed PR", ReviewItem{Status: "DONE", Tags: "repo"}, 3},
		{"closed PR no tags", ReviewItem{Status: "DONE"}, 3},
		{"unknown status", ReviewItem{Status: "OTHER"}, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := prStatusOrder(tt.item)
			if got != tt.expected {
				t.Errorf("prStatusOrder() = %d, want %d", got, tt.expected)
			}
		})
	}
}

func TestPRMetadataStatsFieldsSerialization(t *testing.T) {
	meta := PRMetadata{
		Number:       42,
		Title:        "Add feature",
		ChangedFiles: 5,
		Additions:    120,
		Deletions:    30,
	}

	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}

	// Verify correct JSON key names
	jsonStr := string(data)
	for _, key := range []string{`"changed_files":5`, `"additions":120`, `"deletions":30`} {
		if !strings.Contains(jsonStr, key) {
			t.Errorf("marshaled JSON missing %s; got: %s", key, jsonStr)
		}
	}

	// Roundtrip
	var got PRMetadata
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("json.Unmarshal() error: %v", err)
	}
	if got.ChangedFiles != meta.ChangedFiles {
		t.Errorf("ChangedFiles: got %d, want %d", got.ChangedFiles, meta.ChangedFiles)
	}
	if got.Additions != meta.Additions {
		t.Errorf("Additions: got %d, want %d", got.Additions, meta.Additions)
	}
	if got.Deletions != meta.Deletions {
		t.Errorf("Deletions: got %d, want %d", got.Deletions, meta.Deletions)
	}
}

func TestPRMetadataStatsZeroValues(t *testing.T) {
	// Zero values should serialize as 0 (not omitted) so the client can distinguish
	// a cached entry with no stats from a PR with actual zero changes.
	meta := PRMetadata{Number: 1}
	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}
	jsonStr := string(data)
	for _, key := range []string{`"changed_files":0`, `"additions":0`, `"deletions":0`} {
		if !strings.Contains(jsonStr, key) {
			t.Errorf("marshaled JSON missing zero-value field %s; got: %s", key, jsonStr)
		}
	}
}

func TestPRMetadataStatsRoundtripFromGitHub(t *testing.T) {
	// Simulate the values populated from go-github getters (which return int).
	changedFiles := 3
	additions := 50
	deletions := 10

	meta := PRMetadata{
		Number:       7,
		ChangedFiles: changedFiles,
		Additions:    additions,
		Deletions:    deletions,
	}

	data, _ := json.Marshal(meta)
	var got PRMetadata
	json.Unmarshal(data, &got)

	if got.ChangedFiles != changedFiles {
		t.Errorf("ChangedFiles roundtrip: got %d, want %d", got.ChangedFiles, changedFiles)
	}
	if got.Additions != additions {
		t.Errorf("Additions roundtrip: got %d, want %d", got.Additions, additions)
	}
	if got.Deletions != deletions {
		t.Errorf("Deletions roundtrip: got %d, want %d", got.Deletions, deletions)
	}
}

func TestGetAllReviewsSorting(t *testing.T) {
	// Shuffled list covering all statuses, multiple repos, and various PR numbers.
	items := []ReviewItem{
		{Status: "DONE", Tags: "repo-b", Repo: "repo-b", Number: 10},       // closed
		{Status: "TODO", Tags: "repo-a", Repo: "repo-a", Number: 5},        // open
		{Status: "DONE", Tags: "repo-a,merged", Repo: "repo-a", Number: 3}, // merged
		{Status: "WAITING", Tags: "repo-b", Repo: "repo-b", Number: 1},     // draft
		{Status: "TODO", Tags: "repo-b", Repo: "repo-b", Number: 2},        // open
		{Status: "TODO", Tags: "repo-a", Repo: "repo-a", Number: 1},        // open
		{Status: "DONE", Tags: "repo-a", Repo: "repo-a", Number: 7},        // closed
		{Status: "DONE", Tags: "repo-b,merged", Repo: "repo-b", Number: 4}, // merged
		{Status: "WAITING", Tags: "repo-a", Repo: "repo-a", Number: 9},     // draft
	}

	sort.SliceStable(items, func(i, j int) bool {
		si, sj := prStatusOrder(items[i]), prStatusOrder(items[j])
		if si != sj {
			return si < sj
		}
		if items[i].Repo != items[j].Repo {
			return items[i].Repo < items[j].Repo
		}
		return items[i].Number < items[j].Number
	})

	// Expected: open → draft → merged → closed; within each group: repo-a before repo-b, lower number first.
	type want struct {
		status, repo string
		number       int
	}
	expected := []want{
		{"TODO", "repo-a", 1},
		{"TODO", "repo-a", 5},
		{"TODO", "repo-b", 2},
		{"WAITING", "repo-a", 9},
		{"WAITING", "repo-b", 1},
		{"DONE", "repo-a", 3},  // merged
		{"DONE", "repo-b", 4},  // merged
		{"DONE", "repo-a", 7},  // closed
		{"DONE", "repo-b", 10}, // closed
	}

	if len(items) != len(expected) {
		t.Fatalf("length mismatch: got %d, want %d", len(items), len(expected))
	}
	for i, w := range expected {
		got := items[i]
		if got.Status != w.status || got.Repo != w.repo || got.Number != w.number {
			t.Errorf("[%d] got {%s %s #%d}, want {%s %s #%d}",
				i, got.Status, got.Repo, got.Number, w.status, w.repo, w.number)
		}
	}
}

func TestSortFilesTestsLast(t *testing.T) {
	files := []*utils.DiffFile{
		{NewName: "server/server.go"},
		{NewName: "server/server_test.go"},
		{NewName: "config/config.go"},
		{NewName: "utils/diff_parser_test.go"},
		{NewName: "client.el/test.el"},
		{NewName: "README.md"},
	}

	got := sortFilesTestsLast(files)

	wantOrder := []string{
		"server/server.go",
		"config/config.go",
		"README.md",
		"server/server_test.go",
		"utils/diff_parser_test.go",
		"client.el/test.el",
	}
	for i, w := range wantOrder {
		if got[i].NewName != w {
			t.Errorf("[%d] got %q, want %q", i, got[i].NewName, w)
		}
	}

	// Original slice must not be mutated.
	if files[1].NewName != "server/server_test.go" {
		t.Errorf("input slice was mutated: %q", files[1].NewName)
	}
}

func TestIsTestFile(t *testing.T) {
	tests := []struct {
		file *utils.DiffFile
		want bool
	}{
		{&utils.DiffFile{NewName: "server/server_test.go"}, true},
		{&utils.DiffFile{NewName: "server/server.go"}, false},
		{&utils.DiffFile{NewName: "tests/integration.go"}, true},
		{&utils.DiffFile{NewName: "FooTest.java"}, true},
		{&utils.DiffFile{NewName: "", OrigName: "old_test.go"}, true},
	}
	for i, tc := range tests {
		if got := isTestFile(tc.file); got != tc.want {
			t.Errorf("[%d] isTestFile(%+v) = %v, want %v", i, tc.file, got, tc.want)
		}
	}
}

func TestGetLatestReviewEaseSkipsUnratedRows(t *testing.T) {
	db := setupTestDB(t)

	// No rows at all: empty, no error.
	got, err := db.GetLatestReviewEase(9, "code-review-server")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "" {
		t.Errorf("expected empty rating, got %q", got)
	}

	// A newer ordering-only row must not shadow the rated row.
	if err := db.UpsertReviewEase(9, "code-review-server", "sha-old", "easy"); err != nil {
		t.Fatalf("ease upsert failed: %v", err)
	}
	if err := db.UpsertDiffFileOrdering(9, "code-review-server", "sha-new", `["a"]`); err != nil {
		t.Fatalf("ordering upsert failed: %v", err)
	}

	got, err = db.GetLatestReviewEase(9, "code-review-server")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "easy" {
		t.Errorf("got rating %q, want %q", got, "easy")
	}
}

// detailsWithSubtrees mirrors the element layout PRToFileChangesDetails
// produces: flat metadata, then one element per subtree heading followed by
// that subtree's body.
func detailsWithSubtrees() []string {
	return []string{
		"42",
		"Repo: C-Hipple/code-review-server",
		"*** SUCCESS CI Status\n",
		" build: success\n",
		"*** Diff\n",
		"diff --git a/x.go b/x.go\n+added line\n-removed line\n",
		"*** BODY\n the pr body\n",
		"*** Comments [1]\n",
		" alice: nice change\n",
	}
}

func TestBuildItemLinesRenderOptions(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	section, err := db.GetOrCreateSection("Test Section", 0)
	if err != nil {
		t.Fatalf("failed to create section: %v", err)
	}
	item, err := db.UpsertItem(section.ID, "42", "TODO", "Some PR",
		detailsWithSubtrees(), []string{"code-review-server"}, 0)
	if err != nil {
		t.Fatalf("failed to create item: %v", err)
	}
	r := NewOrgRenderer(db)

	for _, tc := range []struct {
		name    string
		opts    RenderOptions
		want    []string
		notWant []string
	}{
		{
			name:    "compact zero value drops diff and comments",
			opts:    RenderOptions{},
			want:    []string{"CI Status", "build: success", "Repo:"},
			notWant: []string{"*** Diff", "added line", "*** Comments", "alice", "the pr body"},
		},
		{
			name:    "diff opted in",
			opts:    RenderOptions{IncludeDiff: true},
			want:    []string{"*** Diff", "added line", "CI Status"},
			notWant: []string{"*** Comments", "alice", "the pr body"},
		},
		{
			name:    "comments opted in",
			opts:    RenderOptions{IncludeComments: true},
			want:    []string{"*** Comments", "alice", "CI Status"},
			notWant: []string{"*** Diff", "added line", "the pr body"},
		},
		{
			name:    "full render keeps both but never the body",
			opts:    FullRenderOptions(),
			want:    []string{"*** Diff", "added line", "*** Comments", "alice"},
			notWant: []string{"the pr body"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(r.buildItemLines(entryOf(r, item), 2, tc.opts), "")
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("rendered output missing %q:\n%s", want, got)
				}
			}
			for _, notWant := range tc.notWant {
				if strings.Contains(got, notWant) {
					t.Errorf("rendered output should not contain %q:\n%s", notWant, got)
				}
			}
		})
	}
}

func TestDetailSubtree(t *testing.T) {
	for _, tc := range []struct {
		detail string
		want   string
	}{
		{"*** Diff\n", "Diff"},
		{"*** Comments [4]\n", "Comments [4]"},
		{"** TODO Some PR\n", "TODO Some PR"},
		{"Repo: C-Hipple/code-review-server", ""},
		{" build: success\n", ""},
		// A diff body is a single element and must not read as a heading,
		// even when a diff line happens to begin with stars.
		{"diff --git a/x.go b/x.go\n+*** not a heading\n", ""},
		{"***nospace", ""},
	} {
		if got := detailSubtree(tc.detail); got != tc.want {
			t.Errorf("detailSubtree(%q) = %q, want %q", tc.detail, got, tc.want)
		}
	}
}

// entryOf is an item as collectSections hands it to buildItemLines.
func entryOf(r *OrgRenderer, item *database.Item) sectionEntry {
	return sectionEntry{item: item, review: r.parseItemToReviewItem(item, "", 0)}
}

func TestBuildItemLinesIncludesReviewEaseTag(t *testing.T) {
	db := setupTestDB(t)
	enabled := []config.AIFeature{{ID: ai.ReviewEaseID, Enabled: true}}
	config.SetC(config.Config{DB: db, AIFeatures: enabled})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	section, err := db.GetOrCreateSection("Test Section", 0)
	if err != nil {
		t.Fatalf("failed to create section: %v", err)
	}
	details := []string{
		"83",
		"Repo: C-Hipple/code-review-server",
		"https://github.com/C-Hipple/code-review-server/pull/83",
	}
	item, err := db.UpsertItem(section.ID, "83", "TODO", "Debug PR", details, []string{"code-review-server"}, 0)
	if err != nil {
		t.Fatalf("failed to create item: %v", err)
	}
	storeAIResult(t, db, "C-Hipple", "code-review-server", 83, ai.ReviewEaseID, ai.StatusSuccess, "sha-1",
		ai.Result{Report: ai.ReviewEaseReport{Rating: "medium"}})

	r := NewOrgRenderer(db)
	lines := r.buildItemLines(entryOf(r, item), 2, FullRenderOptions())
	if len(lines) == 0 {
		t.Fatal("no lines rendered")
	}
	if !strings.Contains(lines[0], ":code-review-server:medium:") {
		t.Errorf("title line %q missing review-ease tag", lines[0])
	}

	// With the feature off, the headline keeps only the stored tags.
	config.SetC(config.Config{DB: db})
	lines = r.buildItemLines(entryOf(r, item), 2, FullRenderOptions())
	if !strings.Contains(lines[0], ":code-review-server:") || strings.Contains(lines[0], "medium") {
		t.Errorf("title line %q should not include review-ease tag when disabled", lines[0])
	}
}

func TestReviewItemsCarryRequiredTeams(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	section, err := db.GetOrCreateSection("Test Section", 0)
	if err != nil {
		t.Fatalf("failed to create section: %v", err)
	}
	details := []string{
		"83",
		"Repo: C-Hipple/code-review-server",
		"https://github.com/C-Hipple/code-review-server/pull/83",
	}
	if _, err := db.UpsertItem(section.ID, "83", "TODO", "Debug PR", details, []string{"code-review-server"}, 0); err != nil {
		t.Fatalf("failed to create item: %v", err)
	}

	r := NewOrgRenderer(db)

	// Nothing resolved yet: the row renders without team chips rather than
	// failing or waiting on GitHub.
	items, err := r.GetAllReviewItems()
	if err != nil {
		t.Fatalf("GetAllReviewItems: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if len(items[0].RequiredTeams) != 0 {
		t.Errorf("required teams = %+v, want none before a workflow resolves them", items[0].RequiredTeams)
	}

	// The workflow layer caches under the short repo name (see the cache key
	// convention), which is what the item's Repo field carries.
	seed := `[{"name":"Platform","slug":"platform","org":"C-Hipple","status":"changes_requested","mine":true,"personal":false}]`
	if err := db.UpsertPRTeamReviews(83, "code-review-server", seed, ""); err != nil {
		t.Fatalf("failed to seed team reviews: %v", err)
	}

	items, err = r.GetAllReviewItems()
	if err != nil {
		t.Fatalf("GetAllReviewItems: %v", err)
	}
	teams := items[0].RequiredTeams
	if len(teams) != 1 {
		t.Fatalf("required teams = %+v, want the cached entry", teams)
	}
	if teams[0].Name != "Platform" || teams[0].Status != git_tools.TeamReviewChangesRequested || !teams[0].Mine {
		t.Errorf("required team = %+v, want Platform/changes_requested/mine", teams[0])
	}
}

func TestReviewItemsCarryCommentCount(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	section, err := db.GetOrCreateSection("Test Section", 0)
	if err != nil {
		t.Fatalf("failed to create section: %v", err)
	}
	details := []string{
		"84",
		"Repo: C-Hipple/code-review-server",
		"https://github.com/C-Hipple/code-review-server/pull/84",
	}
	if _, err := db.UpsertItem(section.ID, "84", "TODO", "Chatty PR", details, []string{"code-review-server"}, 0); err != nil {
		t.Fatalf("failed to create item: %v", err)
	}

	r := NewOrgRenderer(db)

	// Nothing cached yet: the row simply has no count.
	items, err := r.GetAllReviewItems()
	if err != nil {
		t.Fatalf("GetAllReviewItems: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].CommentCount != 0 {
		t.Errorf("comment count = %d, want 0 before the comments are cached", items[0].CommentCount)
	}

	// Cached the way the workflow writes it: review comments on the code plus
	// the conversation comments converted alongside them, under the short repo
	// name. A bot's comment counts like anyone's: the review shows every author.
	comments := []*github.PullRequestComment{
		{
			ID:       github.Ptr(int64(1)),
			User:     &github.User{Login: github.Ptr("bob")},
			Body:     github.Ptr("Should this be configurable?"),
			Path:     github.Ptr("server/server.go"),
			DiffHunk: github.Ptr("@@ -1,3 +1,4 @@"),
		},
		{
			ID:        github.Ptr(int64(2)),
			User:      &github.User{Login: github.Ptr("C-Hipple")},
			Body:      github.Ptr("Not yet."),
			Path:      github.Ptr("server/server.go"),
			InReplyTo: github.Ptr(int64(1)),
			DiffHunk:  github.Ptr("@@ -1,3 +1,4 @@"),
		},
		{
			ID:   github.Ptr(int64(3)),
			User: &github.User{Login: github.Ptr("github-advanced-security[bot]")},
			Body: github.Ptr("Unused variable."),
			Path: github.Ptr("server/server.go"),
		},
		convertIssueCommentToPRComment(&github.IssueComment{
			ID:   github.Ptr(int64(4)),
			User: &github.User{Login: github.Ptr("carol")},
			Body: github.Ptr("Thanks, merging after CI."),
		}),
	}
	raw, err := json.Marshal(comments)
	if err != nil {
		t.Fatalf("marshal comments: %v", err)
	}
	if err := db.UpsertPRComments(84, "code-review-server", string(raw)); err != nil {
		t.Fatalf("failed to seed comments: %v", err)
	}

	items, err = r.GetAllReviewItems()
	if err != nil {
		t.Fatalf("GetAllReviewItems: %v", err)
	}
	if items[0].CommentCount != 4 {
		t.Errorf("comment count = %d, want 4 (three review comments, the bot's among them, and one conversation comment)", items[0].CommentCount)
	}

	encoded, err := json.Marshal(items[0])
	if err != nil {
		t.Fatalf("marshal review item: %v", err)
	}
	if !strings.Contains(string(encoded), `"comment_count":4`) {
		t.Errorf("review item JSON %s is missing comment_count", encoded)
	}
}

// Merge conflicts reach both forms of the review list: the merge_conflicts
// field the web client reads, and a :conflict: headline tag for the Emacs one.
// Only an open or draft PR reports them; one that closed while conflicting has
// nothing left to resolve.
func TestReviewItemsCarryMergeConflicts(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	section, err := db.GetOrCreateSection("Test Section", 0)
	if err != nil {
		t.Fatalf("failed to create section: %v", err)
	}
	prs := []struct {
		number int
		status string
		// recorded is the mergeability on record, "" for none.
		recorded string
		want     bool
	}{
		{84, "TODO", git_tools.MergeabilityConflicting, true},
		{85, "WAITING", git_tools.MergeabilityConflicting, true},
		{86, "DONE", git_tools.MergeabilityConflicting, false},
		{87, "TODO", git_tools.MergeabilityMergeable, false},
		{88, "TODO", git_tools.MergeabilityUnknown, false},
		{89, "TODO", "", false},
	}
	for _, pr := range prs {
		number := strconv.Itoa(pr.number)
		details := []string{
			number,
			"Repo: C-Hipple/code-review-server",
			"https://github.com/C-Hipple/code-review-server/pull/" + number,
		}
		if _, err := db.UpsertItem(section.ID, number, pr.status, "PR "+number, details, []string{"code-review-server"}, 0); err != nil {
			t.Fatalf("failed to create item %d: %v", pr.number, err)
		}
		if pr.recorded == "" {
			continue
		}
		if err := db.RecordPRMergeability(pr.number, "code-review-server", "sha", pr.recorded); err != nil {
			t.Fatalf("failed to record mergeability for %d: %v", pr.number, err)
		}
	}

	content, items, err := NewOrgRenderer(db).RenderAndGetItems(RenderOptions{})
	if err != nil {
		t.Fatalf("RenderAndGetItems: %v", err)
	}
	byNumber := map[int]ReviewItem{}
	for _, item := range items {
		byNumber[item.Number] = item
	}
	for _, pr := range prs {
		item, ok := byNumber[pr.number]
		if !ok {
			t.Fatalf("no review item for PR %d", pr.number)
		}
		if item.MergeConflicts != pr.want {
			t.Errorf("PR %d (%s, %q recorded): merge_conflicts = %v, want %v",
				pr.number, pr.status, pr.recorded, item.MergeConflicts, pr.want)
		}

		headline := ""
		for _, line := range strings.Split(content, "\n") {
			if strings.Contains(line, " PR "+strconv.Itoa(pr.number)+"\t") {
				headline = line
			}
		}
		if headline == "" {
			t.Fatalf("no headline for PR %d in:\n%s", pr.number, content)
		}
		if got := strings.HasSuffix(headline, ":code-review-server:conflict:"); got != pr.want {
			t.Errorf("PR %d headline %q: conflict tag %v, want %v", pr.number, headline, got, pr.want)
		}
	}

	encoded, err := json.Marshal(byNumber[84])
	if err != nil {
		t.Fatalf("marshal review item: %v", err)
	}
	if !strings.Contains(string(encoded), `"merge_conflicts":true`) {
		t.Errorf("review item JSON %s is missing merge_conflicts", encoded)
	}
}

// The CI on an open or draft PR's head commit reaches both forms of the review
// list: ci_status (with the failed checks) for the web client, and a
// :ci_failing: headline tag for the Emacs one. Only the current head's CI
// counts, and a closed or merged PR has nothing left to fix.
func TestReviewItemsCarryCIStatus(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	section, err := db.GetOrCreateSection("Test Section", 0)
	if err != nil {
		t.Fatalf("failed to create section: %v", err)
	}
	run := func(id int64, name, conclusion string) *github.CheckRun {
		r := &github.CheckRun{ID: github.Ptr(id), Name: github.Ptr(name), App: &github.App{ID: github.Ptr(int64(1))}}
		if conclusion == "" {
			r.Status = github.Ptr("in_progress")
		} else {
			r.Status, r.Conclusion = github.Ptr("completed"), github.Ptr(conclusion)
		}
		return r
	}
	checks := func(rs ...*github.CheckRun) *github.ListCheckRunsResults {
		return &github.ListCheckRunsResults{Total: github.Ptr(len(rs)), CheckRuns: rs}
	}
	// GitHub's combined state with no statuses at all.
	noStatuses := &github.CombinedStatus{State: github.Ptr("pending"), TotalCount: github.Ptr(0)}

	prs := []struct {
		number int
		status string
		// heads are the head SHAs fetched, oldest first; the last is current.
		heads []string
		// ci is cached for ciSHA (the current head when empty); nil for none.
		ci         *CombinedPRStatus
		ciSHA      string
		want       string
		wantFailed []string
	}{
		{90, "TODO", []string{"h90"},
			&CombinedPRStatus{Status: noStatuses, CheckRuns: checks(run(1, "lint", "failure"), run(2, "test", ""))}, "",
			git_tools.CIStateFailure, []string{"lint"}},
		{91, "WAITING", []string{"h91"},
			&CombinedPRStatus{Status: &github.CombinedStatus{State: github.Ptr("failure"), Statuses: []*github.RepoStatus{
				{Context: github.Ptr("ci/jenkins"), State: github.Ptr("failure")}}}}, "",
			git_tools.CIStateFailure, []string{"ci/jenkins"}},
		{92, "DONE", []string{"h92"},
			&CombinedPRStatus{CheckRuns: checks(run(1, "lint", "failure"))}, "",
			"", nil},
		{93, "TODO", []string{"h93"},
			&CombinedPRStatus{Status: noStatuses, CheckRuns: checks(run(1, "lint", "success"), run(2, "test", "skipped"))}, "",
			git_tools.CIStateSuccess, nil},
		{94, "TODO", []string{"h94"},
			&CombinedPRStatus{Status: noStatuses, CheckRuns: checks(run(1, "lint", "success"), run(2, "test", ""))}, "",
			git_tools.CIStatePending, nil},
		// The failure was on the commit before the last push.
		{95, "TODO", []string{"old95", "new95"},
			&CombinedPRStatus{CheckRuns: checks(run(1, "lint", "failure"))}, "old95",
			"", nil},
		// Nothing fetched yet.
		{96, "TODO", nil, nil, "", "", nil},
		// lint failed, then passed on a re-run: only the newest run counts.
		{97, "TODO", []string{"h97"},
			&CombinedPRStatus{CheckRuns: checks(run(1, "lint", "failure"), run(2, "lint", "success"))}, "",
			git_tools.CIStateSuccess, nil},
	}
	for _, pr := range prs {
		number := strconv.Itoa(pr.number)
		details := []string{
			number,
			"Repo: C-Hipple/code-review-server",
			"https://github.com/C-Hipple/code-review-server/pull/" + number,
		}
		if _, err := db.UpsertItem(section.ID, number, pr.status, "PR "+number, details, []string{"code-review-server"}, 0); err != nil {
			t.Fatalf("failed to create item %d: %v", pr.number, err)
		}
		for _, head := range pr.heads {
			if err := db.UpsertPullRequest(pr.number, "code-review-server", head, "base", ""); err != nil {
				t.Fatalf("failed to record head %s for %d: %v", head, pr.number, err)
			}
		}
		if pr.ci == nil {
			continue
		}
		sha := pr.ciSHA
		if sha == "" {
			sha = pr.heads[len(pr.heads)-1]
		}
		raw, err := json.Marshal(pr.ci)
		if err != nil {
			t.Fatalf("marshal CI for %d: %v", pr.number, err)
		}
		if err := db.UpsertCIStatus(pr.number, "code-review-server", sha, string(raw)); err != nil {
			t.Fatalf("failed to cache CI for %d: %v", pr.number, err)
		}
	}

	content, items, err := NewOrgRenderer(db).RenderAndGetItems(RenderOptions{})
	if err != nil {
		t.Fatalf("RenderAndGetItems: %v", err)
	}
	byNumber := map[int]ReviewItem{}
	for _, item := range items {
		byNumber[item.Number] = item
	}
	for _, pr := range prs {
		item, ok := byNumber[pr.number]
		if !ok {
			t.Fatalf("no review item for PR %d", pr.number)
		}
		if item.CIStatus != pr.want {
			t.Errorf("PR %d (%s): ci_status = %q, want %q", pr.number, pr.status, item.CIStatus, pr.want)
		}
		if !slices.Equal(item.CIFailedChecks, pr.wantFailed) {
			t.Errorf("PR %d: ci_failed_checks = %v, want %v", pr.number, item.CIFailedChecks, pr.wantFailed)
		}

		headline := ""
		for _, line := range strings.Split(content, "\n") {
			if strings.Contains(line, " PR "+strconv.Itoa(pr.number)+"\t") {
				headline = line
			}
		}
		if headline == "" {
			t.Fatalf("no headline for PR %d in:\n%s", pr.number, content)
		}
		wantTag := pr.want == git_tools.CIStateFailure
		if got := strings.HasSuffix(headline, ":code-review-server:ci_failing:"); got != wantTag {
			t.Errorf("PR %d headline %q: ci_failing tag %v, want %v", pr.number, headline, got, wantTag)
		}
	}

	encoded, err := json.Marshal(byNumber[90])
	if err != nil {
		t.Fatalf("marshal review item: %v", err)
	}
	if !strings.Contains(string(encoded), `"ci_status":"failure","ci_failed_checks":["lint"]`) {
		t.Errorf("review item JSON %s is missing ci_status/ci_failed_checks", encoded)
	}
	encoded, err = json.Marshal(byNumber[96])
	if err != nil {
		t.Fatalf("marshal review item: %v", err)
	}
	if !strings.Contains(string(encoded), `"ci_status":""`) || strings.Contains(string(encoded), "ci_failed_checks") {
		t.Errorf("review item JSON %s: want an empty ci_status and no ci_failed_checks", encoded)
	}
}

// A conflicting PR with failing CI carries both tags, ahead of its
// review-ease rating.
func TestHeadlineTagOrder(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db, AIFeatures: []config.AIFeature{{ID: ai.ReviewEaseID, Enabled: true}}})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	section, err := db.GetOrCreateSection("Test Section", 0)
	if err != nil {
		t.Fatalf("failed to create section: %v", err)
	}
	details := []string{"98", "Repo: C-Hipple/code-review-server", "https://github.com/C-Hipple/code-review-server/pull/98"}
	item, err := db.UpsertItem(section.ID, "98", "TODO", "PR 98", details, []string{"code-review-server"}, 0)
	if err != nil {
		t.Fatalf("failed to create item: %v", err)
	}
	if err := db.RecordPRMergeability(98, "code-review-server", "h98", git_tools.MergeabilityConflicting); err != nil {
		t.Fatalf("record mergeability: %v", err)
	}
	if err := db.UpsertPullRequest(98, "code-review-server", "h98", "base", ""); err != nil {
		t.Fatalf("record head: %v", err)
	}
	raw, _ := json.Marshal(CombinedPRStatus{CheckRuns: &github.ListCheckRunsResults{Total: github.Ptr(1), CheckRuns: []*github.CheckRun{
		{ID: github.Ptr(int64(1)), Name: github.Ptr("lint"), Status: github.Ptr("completed"), Conclusion: github.Ptr("failure")}}}})
	if err := db.UpsertCIStatus(98, "code-review-server", "h98", string(raw)); err != nil {
		t.Fatalf("cache CI: %v", err)
	}
	storeAIResult(t, db, "C-Hipple", "code-review-server", 98, ai.ReviewEaseID, ai.StatusSuccess, "h98",
		ai.Result{Report: ai.ReviewEaseReport{Rating: "hard"}})

	r := NewOrgRenderer(db)
	lines := r.buildItemLines(entryOf(r, item), 2, RenderOptions{})
	if !strings.HasSuffix(strings.TrimSpace(lines[0]), ":code-review-server:conflict:ci_failing:hard:") {
		t.Errorf("headline %q: want the conflict, ci_failing and review-ease tags in that order", lines[0])
	}
}

func TestDiffFileOrderingCacheRoundtrip(t *testing.T) {
	db := setupTestDB(t)

	// Missing entry returns empty string, no error.
	got, err := db.GetDiffFileOrdering(1, "code-review-server", "sha1")
	if err != nil {
		t.Fatalf("unexpected error on cache miss: %v", err)
	}
	if got != "" {
		t.Errorf("expected empty result on cache miss, got %q", got)
	}

	// Stored entry round-trips, and a re-upsert for the same SHA overwrites.
	if err := db.UpsertDiffFileOrdering(1, "code-review-server", "sha1", `["a","b"]`); err != nil {
		t.Fatalf("upsert failed: %v", err)
	}
	if err := db.UpsertDiffFileOrdering(1, "code-review-server", "sha1", `["b","a"]`); err != nil {
		t.Fatalf("re-upsert failed: %v", err)
	}
	got, err = db.GetDiffFileOrdering(1, "code-review-server", "sha1")
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if got != `["b","a"]` {
		t.Errorf("got %q, want %q", got, `["b","a"]`)
	}
}

func TestApplyReactionsHangsThemOffCommentsAndReviews(t *testing.T) {
	reactions := &git_tools.PRReactions{
		Comments: map[string][]git_tools.Reaction{
			"1": {{Content: "+1", Emoji: "👍", Users: []string{"bob"}, Count: 1, ViewerReacted: false}},
			"3": {{Content: "eyes", Emoji: "👀", Users: []string{"carol"}, Count: 1}},
		},
		Reviews: map[string][]git_tools.Reaction{
			"900": {{Content: "hooray", Emoji: "🎉", Users: []string{"dana"}, Count: 1}},
		},
	}

	comments := []CommentJSON{{ID: "1"}, {ID: "2"}}
	outdated := []CommentJSON{{ID: "3"}}
	reviews := []ReviewJSON{{ID: 900}, {ID: 901}}

	applyCommentReactions(comments, reactions)
	applyCommentReactions(outdated, reactions)
	applyReviewReactions(reviews, reactions)

	if len(comments[0].Reactions) != 1 || comments[0].Reactions[0].Users[0] != "bob" {
		t.Errorf("comment 1 reactions = %+v, want a thumbs-up from bob", comments[0].Reactions)
	}
	// A comment nobody reacted to keeps an empty list rather than gaining an
	// entry, so clients can test it without special-casing.
	if len(comments[1].Reactions) != 0 {
		t.Errorf("comment 2 reactions = %+v, want none", comments[1].Reactions)
	}
	// Outdated comments carry reactions too: an acknowledged comment on code
	// that has since changed is exactly the one you want to stop worrying about.
	if len(outdated[0].Reactions) != 1 || outdated[0].Reactions[0].Content != "eyes" {
		t.Errorf("outdated comment 3 reactions = %+v, want eyes", outdated[0].Reactions)
	}
	if len(reviews[0].Reactions) != 1 || reviews[0].Reactions[0].Emoji != "🎉" {
		t.Errorf("review 900 reactions = %+v, want a hooray", reviews[0].Reactions)
	}
	if len(reviews[1].Reactions) != 0 {
		t.Errorf("review 901 reactions = %+v, want none", reviews[1].Reactions)
	}
}

// A failed or skipped reactions fetch must leave everything else intact rather
// than blanking fields or panicking.
func TestApplyReactionsToleratesAMissingFetch(t *testing.T) {
	comments := []CommentJSON{{ID: "1", Author: "alice"}}
	reviews := []ReviewJSON{{ID: 900, User: "alice"}}

	applyCommentReactions(comments, nil)
	applyReviewReactions(reviews, nil)

	if comments[0].Author != "alice" || len(comments[0].Reactions) != 0 {
		t.Errorf("comment = %+v, want it untouched with no reactions", comments[0])
	}
	if reviews[0].User != "alice" || len(reviews[0].Reactions) != 0 {
		t.Errorf("review = %+v, want it untouched with no reactions", reviews[0])
	}
}

func TestPRState(t *testing.T) {
	mergedAt := &github.Timestamp{Time: time.Now()}
	cases := []struct {
		name string
		pr   *github.PullRequest
		want string
	}{
		{"open", &github.PullRequest{State: github.Ptr("open")}, "open"},
		{"closed unmerged", &github.PullRequest{State: github.Ptr("closed")}, "closed"},
		{"merged", &github.PullRequest{State: github.Ptr("closed"), Merged: github.Ptr(true)}, "merged"},
		{"merged from a listing", &github.PullRequest{State: github.Ptr("closed"), MergedAt: mergedAt}, "merged"},
	}
	for _, c := range cases {
		if got := prState(c.pr); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPRMetadataTimelineTimes(t *testing.T) {
	opened := github.Timestamp{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))}
	if got := timestampString(&opened); got != "2026-01-02T02:04:05Z" {
		t.Errorf("timestampString = %q, want UTC RFC 3339", got)
	}
	if got := timestampString(nil); got != "" {
		t.Errorf("timestampString(nil) = %q, want empty", got)
	}
	if got := timestampString(&github.Timestamp{}); got != "" {
		t.Errorf("timestampString(zero) = %q, want empty", got)
	}

	// An open PR's metadata says nothing about merging or closing.
	data, err := json.Marshal(PRMetadata{Number: 1, CreatedAt: "2026-01-02T02:04:05Z"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"created_at":"2026-01-02T02:04:05Z"`) {
		t.Errorf("created_at missing: %s", data)
	}
	for _, key := range []string{`"merged_at"`, `"closed_at"`, `"merged_by"`} {
		if strings.Contains(string(data), key) {
			t.Errorf("an open PR's metadata has %s: %s", key, data)
		}
	}
}

func TestGetPROmitContent(t *testing.T) {
	db := setupTestDB(t)
	config.SetC(config.Config{DB: db})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	md := PRMetadata{
		Number:  42,
		Title:   "Fast open",
		Author:  "alice",
		BaseRef: "main",
		HeadRef: "feat",
		State:   "open",
		URL:     "https://github.com/acme/widgets/pull/42",
	}
	mdJSON, err := json.Marshal(md)
	if err != nil {
		t.Fatal(err)
	}
	diff := "diff --git a/foo.go b/foo.go\n--- a/foo.go\n+++ b/foo.go\n@@ -1,1 +1,2 @@\n package foo\n+// added\n"
	if err := db.UpsertPRMetadataCache("acme", "widgets", 42, string(mdJSON)); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPullRequest(42, "widgets", "abc123", "def456", diff); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPRComments(42, "widgets", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPRReviews(42, "widgets", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPRCommits(42, "widgets", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPRReviewThreads(42, "widgets", "[]"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertPRReactions(42, "widgets", "{}"); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertRequestedReviewers(42, "widgets", `{"users":[],"teams":[]}`); err != nil {
		t.Fatal(err)
	}

	h := &RPCHandler{}

	var withContent GetPRReply
	if err := h.GetPR(&GetPRstructArgs{Owner: "acme", Repo: "widgets", Number: 42}, &withContent); err != nil {
		t.Fatalf("GetPR default: %v", err)
	}
	if withContent.Content == "" {
		t.Error("GetPR without OmitContent returned empty Content")
	}
	if !strings.Contains(withContent.Diff, "// added") {
		t.Errorf("GetPR Diff missing hunk: %q", withContent.Diff)
	}

	var omitted GetPRReply
	if err := h.GetPR(&GetPRstructArgs{Owner: "acme", Repo: "widgets", Number: 42, OmitContent: true}, &omitted); err != nil {
		t.Fatalf("GetPR OmitContent: %v", err)
	}
	if omitted.Content != "" {
		t.Errorf("GetPR with OmitContent returned non-empty Content (%d bytes)", len(omitted.Content))
	}
	if omitted.Diff != withContent.Diff {
		t.Errorf("GetPR with OmitContent changed Diff: got %q, want %q", omitted.Diff, withContent.Diff)
	}
	if omitted.Metadata == nil || omitted.Metadata.Title != "Fast open" {
		t.Errorf("GetPR with OmitContent lost metadata: %+v", omitted.Metadata)
	}
}
