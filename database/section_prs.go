package database

import (
	"database/sql"
	"time"
)

// SectionPR is a pull request someone put into a section by name (crs
// -add-pr), rather than a workflow finding it there. It stays in the section
// until it closes or is taken out again, or, one added as a draft to a section
// for drafts, until it is ready for review.
type SectionPR struct {
	Section string
	Owner   string
	Repo    string
	Number  int
	// Draft is whether the PR was a draft when it was last added.
	Draft bool
}

// What a SectionPRRequest asks for.
const (
	SectionPRAdd    = "add"
	SectionPRRemove = "remove"
)

// SectionPRRequest is a command to put a PR into a section, or take it out,
// waiting for a running server to carry it out: the command line has neither
// the server's plugin runs nor its clients.
type SectionPRRequest struct {
	ID int64
	// Action is SectionPRAdd or SectionPRRemove.
	Action string
	SectionPR
	// Claimed is whether a server has taken the request, Finished whether it
	// is done with it; Failed and Message are then how it went.
	Claimed  bool
	Finished bool
	Failed   bool
	Message  string
}

const (
	// sectionPRClaimExpiry is how long a server gets to finish a request it
	// claimed before another may take it: longer than waiting out a workflow
	// cycle takes, so only a server that has gone away loses one. Carrying a
	// request out twice does no harm.
	sectionPRClaimExpiry = 10 * time.Minute
	// sectionPRRequestRetention is how long a finished request is kept.
	sectionPRRequestRetention = 24 * time.Hour
)

// sectionPRTime formats a time so that later ones sort after earlier ones.
func sectionPRTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05.000000")
}

// AddSectionPR records that a PR was put into a section. Adding one that is
// there already only updates whether it was a draft.
func (db *DB) AddSectionPR(pr SectionPR) error {
	_, err := db.conn.Exec(
		`INSERT INTO SectionPRs (section_name, owner, repo, pr_number, added_at, draft)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(section_name, owner, repo, pr_number) DO UPDATE SET draft = excluded.draft`,
		pr.Section, pr.Owner, pr.Repo, pr.Number, sectionPRTime(time.Now()), pr.Draft,
	)
	return err
}

// RemoveSectionPR forgets that a PR was put into a section, and reports
// whether it had been.
func (db *DB) RemoveSectionPR(pr SectionPR) (bool, error) {
	res, err := db.conn.Exec(
		`DELETE FROM SectionPRs WHERE section_name = ? AND owner = ? AND repo = ? AND pr_number = ?`,
		pr.Section, pr.Owner, pr.Repo, pr.Number,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RemoveDraftSectionPR forgets a PR that was put into a section as a draft. One
// added again since it became ready for review was put there as it is, and
// stays.
func (db *DB) RemoveDraftSectionPR(pr SectionPR) error {
	_, err := db.conn.Exec(
		`DELETE FROM SectionPRs WHERE section_name = ? AND owner = ? AND repo = ? AND pr_number = ? AND draft`,
		pr.Section, pr.Owner, pr.Repo, pr.Number,
	)
	return err
}

// RenameSectionPR moves a record to the name its repository goes by now, and
// reports whether there was one to move: a record removed in the meantime
// isn't brought back.
func (db *DB) RenameSectionPR(pr SectionPR, owner, repo string) (bool, error) {
	res, err := db.conn.Exec(
		`UPDATE OR REPLACE SectionPRs SET owner = ?, repo = ?
		 WHERE section_name = ? AND owner = ? AND repo = ? AND pr_number = ?`,
		owner, repo, pr.Section, pr.Owner, pr.Repo, pr.Number,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// HasSectionPR reports whether a PR was put into a section.
func (db *DB) HasSectionPR(pr SectionPR) (bool, error) {
	var n int
	err := db.conn.QueryRow(
		`SELECT COUNT(*) FROM SectionPRs WHERE section_name = ? AND owner = ? AND repo = ? AND pr_number = ?`,
		pr.Section, pr.Owner, pr.Repo, pr.Number,
	).Scan(&n)
	return n > 0, err
}

// GetSectionPR returns the record of a PR put into a section, or nil when it
// wasn't. pr's Draft is ignored.
func (db *DB) GetSectionPR(pr SectionPR) (*SectionPR, error) {
	err := db.conn.QueryRow(
		`SELECT draft FROM SectionPRs WHERE section_name = ? AND owner = ? AND repo = ? AND pr_number = ?`,
		pr.Section, pr.Owner, pr.Repo, pr.Number,
	).Scan(&pr.Draft)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pr, nil
}

// GetSectionPRs returns every PR put into a section, oldest first.
func (db *DB) GetSectionPRs() ([]SectionPR, error) {
	rows, err := db.conn.Query(`SELECT section_name, owner, repo, pr_number, draft FROM SectionPRs ORDER BY added_at, rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var prs []SectionPR
	for rows.Next() {
		var pr SectionPR
		if err := rows.Scan(&pr.Section, &pr.Owner, &pr.Repo, &pr.Number, &pr.Draft); err != nil {
			return nil, err
		}
		prs = append(prs, pr)
	}
	return prs, rows.Err()
}

// RequestSectionPR queues a request for a running server and returns its ID.
func (db *DB) RequestSectionPR(action string, pr SectionPR) (int64, error) {
	now := time.Now()
	if _, err := db.conn.Exec(
		`DELETE FROM SectionPRRequests WHERE finished_at != '' AND finished_at < ?`,
		sectionPRTime(now.Add(-sectionPRRequestRetention)),
	); err != nil {
		return 0, err
	}
	res, err := db.conn.Exec(
		`INSERT INTO SectionPRRequests (action, section_name, owner, repo, pr_number, requested_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		action, pr.Section, pr.Owner, pr.Repo, pr.Number, sectionPRTime(now),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const sectionPRRequestColumns = `id, action, section_name, owner, repo, pr_number, claimed_at != '', finished_at != '', failed, message`

func scanSectionPRRequest(row *sql.Row) (*SectionPRRequest, error) {
	var r SectionPRRequest
	err := row.Scan(&r.ID, &r.Action, &r.Section, &r.Owner, &r.Repo, &r.Number, &r.Claimed, &r.Finished, &r.Failed, &r.Message)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// GetSectionPRRequest returns a request as it stands, or nil when there is no
// such request.
func (db *DB) GetSectionPRRequest(id int64) (*SectionPRRequest, error) {
	return scanSectionPRRequest(db.conn.QueryRow(
		`SELECT `+sectionPRRequestColumns+` FROM SectionPRRequests WHERE id = ?`, id))
}

// ClaimSectionPRRequest takes the oldest request no server has, or whose
// server went away with it, and returns nil when there is none. Of several
// servers asking, one gets it. A request waits for an earlier one about the
// same PR, so adding a PR and then removing it can't end the other way round.
func (db *DB) ClaimSectionPRRequest() (*SectionPRRequest, error) {
	now := time.Now()
	return scanSectionPRRequest(db.conn.QueryRow(
		`UPDATE SectionPRRequests SET claimed_at = ?
		 WHERE id = (
			SELECT id FROM SectionPRRequests r
			WHERE finished_at = '' AND claimed_at < ?
			AND NOT EXISTS (
				SELECT 1 FROM SectionPRRequests e
				WHERE e.id < r.id AND e.finished_at = ''
				AND e.owner = r.owner AND e.repo = r.repo AND e.pr_number = r.pr_number
			)
			ORDER BY id LIMIT 1
		 )
		 RETURNING `+sectionPRRequestColumns,
		sectionPRTime(now), sectionPRTime(now.Add(-sectionPRClaimExpiry))))
}

// FinishSectionPRRequest records how a claimed request went.
func (db *DB) FinishSectionPRRequest(id int64, failed bool, message string) error {
	_, err := db.conn.Exec(
		`UPDATE SectionPRRequests SET finished_at = ?, failed = ?, message = ? WHERE id = ?`,
		sectionPRTime(time.Now()), failed, message, id,
	)
	return err
}

// LastSectionPRRequestFinish says when a request last finished, on any
// server, as a string that changes with each one; empty when none has.
func (db *DB) LastSectionPRRequestFinish() (string, error) {
	var at string
	err := db.conn.QueryRow(`SELECT COALESCE(MAX(finished_at), '') FROM SectionPRRequests`).Scan(&at)
	return at, err
}
