package database

import (
	"database/sql"
	"time"
)

// PinnedPR is a pull request pinned by the reviewer so it always shows up in
// the "pinned" section at the top of the review list, regardless of whether
// any workflow currently lists it.
type PinnedPR struct {
	Owner    string
	Repo     string
	Number   int
	PinnedAt time.Time
}

// PinPR records a PR as pinned. Pinning an already-pinned PR is a no-op and
// keeps its original pinned_at timestamp. Owner and repo match
// case-insensitively via COLLATE NOCASE.
func (db *DB) PinPR(owner, repo string, prNumber int) error {
	_, err := db.conn.Exec(
		`INSERT INTO PinnedPRs (owner, repo, pr_number, pinned_at)
		 VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(owner, repo, pr_number) DO NOTHING`,
		owner, repo, prNumber,
	)
	return err
}

// UnpinPR removes a PR from the pinned set. Unpinning a PR that is not pinned
// is a no-op.
func (db *DB) UnpinPR(owner, repo string, prNumber int) error {
	_, err := db.conn.Exec(
		`DELETE FROM PinnedPRs WHERE owner = ? AND repo = ? AND pr_number = ?`,
		owner, repo, prNumber,
	)
	return err
}

// IsPRPinned reports whether the PR is currently pinned.
func (db *DB) IsPRPinned(owner, repo string, prNumber int) (bool, error) {
	var one int
	err := db.conn.QueryRow(
		`SELECT 1 FROM PinnedPRs WHERE owner = ? AND repo = ? AND pr_number = ? LIMIT 1`,
		owner, repo, prNumber,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// GetPinnedPRs returns every pinned PR, most recently pinned first.
func (db *DB) GetPinnedPRs() ([]PinnedPR, error) {
	rows, err := db.conn.Query(
		`SELECT owner, repo, pr_number, pinned_at
		 FROM PinnedPRs
		 ORDER BY pinned_at DESC, rowid DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var pinned []PinnedPR
	for rows.Next() {
		var p PinnedPR
		var pinnedAt sql.NullString
		if err := rows.Scan(&p.Owner, &p.Repo, &p.Number, &pinnedAt); err != nil {
			return nil, err
		}
		p.PinnedAt = parseSQLiteTime(pinnedAt.String)
		pinned = append(pinned, p)
	}
	return pinned, rows.Err()
}

// FindPRNames returns the owner and repo as the PR's metadata is cached under,
// for names that may be spelled in another case: what is stored for a PR (its
// local comments, its plugins' results) is found by the exact ones. It prefers
// the names as given, and returns them when nothing is cached for the PR (ok
// is false).
func (db *DB) FindPRNames(owner, repo string, prNumber int) (cachedOwner, cachedRepo string, ok bool, err error) {
	err = db.conn.QueryRow(
		`SELECT owner, repo FROM PRMetadataCache
		 WHERE owner = ?1 COLLATE NOCASE AND repo = ?2 COLLATE NOCASE AND pr_number = ?3
		 ORDER BY owner = ?1 AND repo = ?2 DESC
		 LIMIT 1`,
		owner, repo, prNumber,
	).Scan(&cachedOwner, &cachedRepo)
	if err == sql.ErrNoRows {
		return owner, repo, false, nil
	}
	if err != nil {
		return owner, repo, false, err
	}
	return cachedOwner, cachedRepo, true, nil
}

// GetPRMetadataCacheCaseInsensitive looks up cached metadata for a PR using
// exact match first and falling back to case-insensitive owner/repo matching,
// since a PR may be pinned with different casing than the workflow or cache
// recorded.
func (db *DB) GetPRMetadataCacheCaseInsensitive(owner, repo string, prNumber int) (string, error) {
	raw, err := db.GetPRMetadataCache(owner, repo, prNumber)
	if err != nil || raw != "" {
		return raw, err
	}
	var metadataJSON string
	err = db.conn.QueryRow(
		`SELECT metadata_json FROM PRMetadataCache
		 WHERE owner = ? COLLATE NOCASE AND repo = ? COLLATE NOCASE AND pr_number = ?
		 LIMIT 1`,
		owner, repo, prNumber,
	).Scan(&metadataJSON)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return metadataJSON, nil
}
