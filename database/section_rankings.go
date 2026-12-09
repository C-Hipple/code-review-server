package database

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// RankedPR is one PR's place in a section's ranking. Repo is the short repo
// name, as in the other cache tables.
type RankedPR struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	// Score is the expected review-priority level the decisions API gave it;
	// higher is sooner. Confidence is the probability of its likeliest level.
	Score      float64 `json:"score"`
	Confidence float64 `json:"confidence"`
}

// SectionRanking is the order a section's PRs are to be reviewed in, highest
// priority first, as the last ranking left it.
type SectionRanking struct {
	Section string
	// Digest identifies what was asked (ranking.Digest): the same digest
	// again means the stored ranking still answers.
	Digest   string
	Provider string
	Model    string
	PRs      []RankedPR
	RankedAt time.Time
}

// UpsertSectionRanking stores a section's ranking, replacing the last one.
func (db *DB) UpsertSectionRanking(r SectionRanking) error {
	prs := r.PRs
	if prs == nil {
		prs = []RankedPR{}
	}
	data, err := json.Marshal(prs)
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(
		`INSERT INTO SectionRankings (section_name, digest, provider, model, ranking_json, ranked_at)
		 VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(section_name) DO UPDATE SET
			digest = excluded.digest,
			provider = excluded.provider,
			model = excluded.model,
			ranking_json = excluded.ranking_json,
			ranked_at = excluded.ranked_at`,
		r.Section, r.Digest, r.Provider, r.Model, string(data),
	)
	return err
}

// GetSectionRanking returns a section's stored ranking; ok is false when it
// has none.
func (db *DB) GetSectionRanking(section string) (r SectionRanking, ok bool, err error) {
	row := db.conn.QueryRow(
		`SELECT section_name, digest, provider, model, ranking_json, ranked_at
		 FROM SectionRankings WHERE section_name = ?`, section)
	r, err = scanSectionRanking(row)
	if err == sql.ErrNoRows {
		return SectionRanking{}, false, nil
	}
	if err != nil {
		return SectionRanking{}, false, err
	}
	return r, true, nil
}

// GetSectionRankings returns every stored ranking, by section.
func (db *DB) GetSectionRankings() (map[string]SectionRanking, error) {
	rows, err := db.conn.Query(
		`SELECT section_name, digest, provider, model, ranking_json, ranked_at FROM SectionRankings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rankings := map[string]SectionRanking{}
	for rows.Next() {
		r, err := scanSectionRanking(rows)
		if err != nil {
			return nil, err
		}
		rankings[r.Section] = r
	}
	return rankings, rows.Err()
}

// DeleteSectionRankingsNotIn drops the rankings of every section not in
// keep: those no workflow ranks any more.
func (db *DB) DeleteSectionRankingsNotIn(keep []string) (int64, error) {
	query := "DELETE FROM SectionRankings"
	args := make([]any, len(keep))
	if len(keep) > 0 {
		query += " WHERE section_name NOT IN (?" + strings.Repeat(", ?", len(keep)-1) + ")"
		for i, s := range keep {
			args[i] = s
		}
	}
	res, err := db.conn.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanSectionRanking(row interface{ Scan(...any) error }) (SectionRanking, error) {
	var r SectionRanking
	var data string
	var rankedAt sql.NullString
	if err := row.Scan(&r.Section, &r.Digest, &r.Provider, &r.Model, &data, &rankedAt); err != nil {
		return SectionRanking{}, err
	}
	r.RankedAt = parseSQLiteTime(rankedAt.String)
	// An unreadable ranking is no ranking: the section falls back to its
	// usual order until the next one is stored.
	if json.Unmarshal([]byte(data), &r.PRs) != nil {
		r.PRs = nil
	}
	return r, nil
}
