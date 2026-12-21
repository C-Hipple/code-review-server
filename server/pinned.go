package server

import (
	"crs/config"
	"crs/database"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// PinnedSectionName is the synthetic section prepended above every configured
// section whenever at least one PR is pinned.
const PinnedSectionName = "pinned"

// pinnedOrgTag is the org headline tag added to pinned PRs.
const pinnedOrgTag = "pinned"

type prLookupKey struct {
	owner  string
	repo   string
	number int
}

func makePRLookupKey(owner, repo string, number int) prLookupKey {
	return prLookupKey{
		owner:  strings.ToLower(strings.TrimSpace(owner)),
		repo:   strings.ToLower(strings.TrimSpace(repo)),
		number: number,
	}
}

type PinPRArgs struct {
	Owner  string `json:"Owner"`
	Repo   string `json:"Repo"`
	Number int    `json:"Number"`
}

type PinPRReply struct {
	Okay   bool `json:"okay"`
	Pinned bool `json:"pinned"`
}

// PinPR marks a PR as pinned in the database so it always appears in the
// "pinned" section above the first section, whether or not any workflow lists
// it.
func (h *RPCHandler) PinPR(args *PinPRArgs, reply *PinPRReply) error {
	owner := strings.TrimSpace(args.Owner)
	repo := strings.TrimSpace(args.Repo)
	if owner == "" || repo == "" || args.Number <= 0 {
		return fmt.Errorf("owner, repo, and positive PR number are required")
	}
	db := config.C().DB
	if db == nil {
		return fmt.Errorf("no database configured")
	}
	if err := db.PinPR(owner, repo, args.Number); err != nil {
		slog.Error("Error pinning PR", "owner", owner, "repo", repo, "pr", args.Number, "error", err)
		return err
	}
	NoteReviewListMayHaveChanged()
	reply.Okay = true
	reply.Pinned = true
	return nil
}

type UnpinPRArgs struct {
	Owner  string `json:"Owner"`
	Repo   string `json:"Repo"`
	Number int    `json:"Number"`
}

type UnpinPRReply struct {
	Okay   bool `json:"okay"`
	Pinned bool `json:"pinned"`
}

// UnpinPR removes a PR from the pinned set in the database.
func (h *RPCHandler) UnpinPR(args *UnpinPRArgs, reply *UnpinPRReply) error {
	owner := strings.TrimSpace(args.Owner)
	repo := strings.TrimSpace(args.Repo)
	if owner == "" || repo == "" || args.Number <= 0 {
		return fmt.Errorf("owner, repo, and positive PR number are required")
	}
	db := config.C().DB
	if db == nil {
		return fmt.Errorf("no database configured")
	}
	if err := db.UnpinPR(owner, repo, args.Number); err != nil {
		slog.Error("Error unpinning PR", "owner", owner, "repo", repo, "pr", args.Number, "error", err)
		return err
	}
	NoteReviewListMayHaveChanged()
	reply.Okay = true
	reply.Pinned = false
	return nil
}

// buildPinnedSectionEntry builds a sectionEntry for a pinned PR that is not
// currently present in any workflow section, hydrating as much metadata as the
// local DB caches hold (PRMetadataCache, comments, CI, teams, mergeability,
// AI review-ease) and falling back to a minimal entry when uncached.
func (r *OrgRenderer) buildPinnedSectionEntry(p database.PinnedPR, priority int) sectionEntry {
	var meta PRMetadata
	hasMeta := false
	if raw, err := r.db.GetPRMetadataCacheCaseInsensitive(p.Owner, p.Repo, p.Number); err != nil {
		slog.Warn("Error loading metadata cache for pinned PR", "owner", p.Owner, "repo", p.Repo, "pr", p.Number, "error", err)
	} else if raw != "" {
		if err := json.Unmarshal([]byte(raw), &meta); err != nil {
			slog.Warn("Error decoding metadata cache for pinned PR", "owner", p.Owner, "repo", p.Repo, "pr", p.Number, "error", err)
		} else {
			hasMeta = true
		}
	}

	title := meta.Title
	if title == "" {
		title = fmt.Sprintf("%s/%s #%d", p.Owner, p.Repo, p.Number)
	}
	url := meta.URL
	if url == "" {
		url = fmt.Sprintf("https://github.com/%s/%s/pull/%d", p.Owner, p.Repo, p.Number)
	}

	status := "TODO"
	tags := []string{p.Repo}
	if hasMeta {
		state := strings.ToLower(meta.State)
		switch {
		case state == "merged" || meta.MergedAt != "":
			status = "DONE"
			tags = append(tags, "merged")
		case state == "closed":
			status = "DONE"
		case meta.Draft:
			status = "WAITING"
			tags = append(tags, "draft")
		}
	}

	createdAt := p.PinnedAt
	if meta.CreatedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, meta.CreatedAt); err == nil {
			createdAt = parsed
		}
	}

	details := []string{
		fmt.Sprintf("%d", p.Number),
		fmt.Sprintf("Repo: %s/%s", p.Owner, p.Repo),
		fmt.Sprintf("%s\n", url),
		fmt.Sprintf("Title: %s\n", title),
	}
	if meta.Author != "" {
		details = append(details, fmt.Sprintf("Author: %s\n", meta.Author))
	}
	if meta.HeadRef != "" {
		details = append(details, fmt.Sprintf("Branch: %s\n", meta.HeadRef))
	}
	if hasMeta {
		details = append(details,
			fmt.Sprintf("Requested Reviewers: %s\n", strings.Join(meta.Reviewers, ", ")),
			fmt.Sprintf("Requested Teams: %s\n", strings.Join(meta.RequestedTeams, ", ")),
		)
		if status == "TODO" {
			details = append(details,
				fmt.Sprintf("Approved By: %s\n", strings.Join(meta.ApprovedBy, ", ")),
				fmt.Sprintf("Changes Requested By: %s\n", strings.Join(meta.ChangesRequestedBy, ", ")),
				fmt.Sprintf("Commented By: %s\n", strings.Join(meta.CommentedBy, ", ")),
			)
		}
		if meta.MergedAt != "" {
			details = append(details, fmt.Sprintf("Merged at: %s\n", meta.MergedAt))
		}
	}

	detailsBytes, _ := json.Marshal(details)
	tagsBytes, _ := json.Marshal(tags)

	item := &database.Item{
		Identifier:  fmt.Sprintf("%s/%s-%d", p.Owner, p.Repo, p.Number),
		Status:      status,
		Title:       title,
		DetailsJSON: string(detailsBytes),
		Tags:        string(tagsBytes),
		CreatedAt:   createdAt,
	}

	review := r.parseItemToReviewItem(item, PinnedSectionName, priority)
	review.Pinned = true
	return sectionEntry{item: item, review: review}
}
