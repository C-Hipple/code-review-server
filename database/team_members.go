package database

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// Who is on a team changes on the scale of weeks, yet every PR the team is
// asked to review wants to know, so the forge's answer is kept here and read
// until the caller's freshness limit (git_tools.TeamMembersTTL) runs out. Org
// and slug are stored lowercased: GitHub matches both without regard to case,
// and the same team arrives spelled differently from different APIs.

// TeamMemberList is a team's members as the forge last listed them.
type TeamMemberList struct {
	Org     string
	Slug    string
	Members []string
	// FetchedAt is when the forge gave the list (UTC, to the second).
	FetchedAt time.Time
}

// UpsertTeamMembers stores org/slug's members as fetched at fetchedAt,
// replacing the list stored before.
func (db *DB) UpsertTeamMembers(org, slug string, members []string, fetchedAt time.Time) error {
	if members == nil {
		members = []string{}
	}
	data, err := json.Marshal(members)
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(
		`INSERT INTO TeamMembers (org, slug, members_json, fetched_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(org, slug) DO UPDATE SET
			members_json = excluded.members_json,
			fetched_at = excluded.fetched_at`,
		strings.ToLower(org), strings.ToLower(slug), string(data),
		fetchedAt.UTC().Format(sqliteTimeLayout),
	)
	return err
}

// GetTeamMembers returns org/slug's stored members, however old; ok is false
// when none are stored. Whether they are fresh enough is the caller's call.
func (db *DB) GetTeamMembers(org, slug string) (list TeamMemberList, ok bool, err error) {
	var data string
	var fetchedAt sql.NullString
	err = db.conn.QueryRow(
		`SELECT org, slug, members_json, fetched_at FROM TeamMembers WHERE org = ? AND slug = ?`,
		strings.ToLower(org), strings.ToLower(slug),
	).Scan(&list.Org, &list.Slug, &data, &fetchedAt)
	if err == sql.ErrNoRows {
		return TeamMemberList{}, false, nil
	}
	if err != nil {
		return TeamMemberList{}, false, err
	}
	// An unreadable list is no list: the caller asks the forge again.
	if json.Unmarshal([]byte(data), &list.Members) != nil {
		return TeamMemberList{}, false, nil
	}
	if list.Members == nil {
		list.Members = []string{}
	}
	list.FetchedAt = parseSQLiteTime(fetchedAt.String)
	return list, true, nil
}

// DeleteTeamMembersFetchedBefore drops every list fetched before cutoff, which
// is never read again once past the freshness limit, only fetched anew.
func (db *DB) DeleteTeamMembersFetchedBefore(cutoff time.Time) (int64, error) {
	res, err := db.conn.Exec(
		`DELETE FROM TeamMembers WHERE fetched_at < ?`,
		cutoff.UTC().Format(sqliteTimeLayout),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
