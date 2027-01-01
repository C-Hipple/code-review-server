package database

import (
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type DB struct {
	conn *sql.DB
}

type Section struct {
	ID          int64
	SectionName string
	Priority    int
}

type Item struct {
	ID          int64
	SectionID   int64
	Identifier  string
	Status      string
	Title       string
	DetailsJSON string // JSON array of detail lines
	Tags        string // Comma-separated tags
	TTL         int64
	CreatedAt   time.Time
	Workflows   string // JSON array of workflow names that maintain this item
}

type LocalComment struct {
	ID        int64
	Owner     string // GitHub owner/org
	Repo      string // GitHub repository name
	Number    int    // PR number
	Filename  string // going to be the rel file like src/main.rs
	Position  int64
	Body      *string
	ReplyToID *int64 // ID of the comment being replied to, or nil if top-level
	// HeadSHA is the head of the PR whose diff Position counts rows of. Empty
	// for a comment written before it was recorded, or on a PR that wasn't
	// cached.
	HeadSHA string
}

func NewDB(dbPath string) (*DB, error) {
	// Ensure directory exists
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}

	conn, err := sql.Open("sqlite3", dbPath+"?_foreign_keys=1&_busy_timeout=30000")
	if err != nil {
		return nil, err
	}

	db := &DB{conn: conn}
	conn.SetMaxOpenConns(1)

	// Enable WAL mode and other optimizations
	_, err = conn.Exec("PRAGMA journal_mode=WAL;")
	if err != nil {
		slog.Error("Failed to enable WAL mode", "error", err)
	}
	_, err = conn.Exec("PRAGMA synchronous=NORMAL;")
	if err != nil {
		slog.Error("Failed to set synchronous mode", "error", err)
	}

	if err := db.initSchema(); err != nil {
		conn.Close()
		return nil, err
	}

	slog.Info("Database connection established and schema initialized", "path", dbPath)
	return db, nil
}

func (db *DB) Close() error {
	return db.conn.Close()
}

func (db *DB) initSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS sections (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		section_name TEXT NOT NULL,
		priority INTEGER DEFAULT 0,
		UNIQUE(section_name)
	);

	CREATE TABLE IF NOT EXISTS items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		section_id INTEGER NOT NULL,
		identifier TEXT NOT NULL,
		status TEXT NOT NULL,
		title TEXT NOT NULL,
		details_json TEXT NOT NULL,
		tags TEXT DEFAULT '',
		ttl INTEGER DEFAULT 0,
		workflows TEXT NOT NULL DEFAULT '[]',
		UNIQUE(section_id, identifier),
		FOREIGN KEY(section_id) REFERENCES sections(id) ON DELETE CASCADE
	);

		CREATE TABLE IF NOT EXISTS LocalComment (
			id INTEGER PRIMARY KEY,
			owner TEXT NOT NULL,
			repo TEXT NOT NULL,
			number INTEGER NOT NULL,
			filename TEXT NOT NULL,
			position INTEGER NOT NULL,
			body TEXT,
			reply_to_id INTEGER,
			head_sha TEXT NOT NULL DEFAULT ''
		);

		CREATE TABLE IF NOT EXISTS Feedback (
			id INTEGER PRIMARY KEY,
			owner TEXT NOT NULL,
			repo TEXT NOT NULL,
			number INTEGER NOT NULL,
			body TEXT,
			UNIQUE(owner, repo, number)
		);

	CREATE TABLE IF NOT EXISTS PullRequests (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		latest_sha TEXT NOT NULL,
		body TEXT NOT NULL,
		UNIQUE(pr_number, repo, latest_sha)
	);

	CREATE TABLE IF NOT EXISTS PRComments (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		comments_json TEXT NOT NULL,
		UNIQUE(pr_number, repo)
	);

	CREATE TABLE IF NOT EXISTS RequestedReviewers (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		reviewers_json TEXT NOT NULL,
		UNIQUE(pr_number, repo)
	);

	CREATE TABLE IF NOT EXISTS PRReviews (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		reviews_json TEXT NOT NULL,
		UNIQUE(pr_number, repo)
	);

	CREATE TABLE IF NOT EXISTS PRCommits (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		commits_json TEXT NOT NULL,
		UNIQUE(pr_number, repo)
	);

	CREATE TABLE IF NOT EXISTS PRReviewThreads (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		threads_json TEXT NOT NULL,
		UNIQUE(pr_number, repo)
	);

	CREATE TABLE IF NOT EXISTS PRReactions (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		reactions_json TEXT NOT NULL,
		UNIQUE(pr_number, repo)
	);

	CREATE TABLE IF NOT EXISTS PRTeamReviews (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		teams_json TEXT NOT NULL,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		pr_updated_at TEXT NOT NULL DEFAULT '',
		UNIQUE(pr_number, repo)
	);

	-- Who is on each team, as the forge last listed them (see
	-- team_members.go): one row per team, org and slug lowercased, replaced
	-- whole. Additive, like AIResults.
	CREATE TABLE IF NOT EXISTS TeamMembers (
		org TEXT NOT NULL,
		slug TEXT NOT NULL,
		members_json TEXT NOT NULL DEFAULT '[]',
		fetched_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(org, slug)
	);

	-- Whether each PR merges cleanly, as GitHub last answered for head_sha (see
	-- RecordPRMergeability). Additive, like AIResults.
	CREATE TABLE IF NOT EXISTS PRMergeability (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		head_sha TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL DEFAULT '',
		UNIQUE(pr_number, repo)
	);

	CREATE TABLE IF NOT EXISTS CIStatus (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		sha TEXT NOT NULL,
		status_json TEXT NOT NULL,
		UNIQUE(pr_number, repo, sha)
	);

	CREATE TABLE IF NOT EXISTS PRMetadataCache (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		owner TEXT NOT NULL,
		metadata_json TEXT NOT NULL,
		cached_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(pr_number, repo, owner)
	);

	CREATE TABLE IF NOT EXISTS PluginResults (
		id INTEGER PRIMARY KEY,
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		plugin_name TEXT NOT NULL,
		result TEXT NOT NULL,
		status TEXT DEFAULT 'success',
		sha TEXT DEFAULT '',
		call_type TEXT DEFAULT '',
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(owner, repo, pr_number, plugin_name)
	);

	-- One row per AI feature per PR (see ai_results.go). Additive: nothing else
	-- reads it, so a binary that predates it simply ignores the table.
	CREATE TABLE IF NOT EXISTS AIResults (
		id INTEGER PRIMARY KEY,
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		feature_name TEXT NOT NULL,
		result TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT '',
		sha TEXT NOT NULL DEFAULT '',
		input_hash TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(owner, repo, pr_number, feature_name)
	);

	-- A PR's diff between two of its commits, for the filtered diffs (see
	-- filtered_diffs.go). Keyed by the commit pair rather than the filter,
	-- since filters that land on the same baseline share one diff. Additive,
	-- like AIResults.
	CREATE TABLE IF NOT EXISTS PRFilteredDiffs (
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		base_sha TEXT NOT NULL,
		head_sha TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT '',
		diff TEXT NOT NULL DEFAULT '',
		message TEXT NOT NULL DEFAULT '',
		version INTEGER NOT NULL DEFAULT 0,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(owner, repo, pr_number, base_sha, head_sha)
	);

	-- The order a ranked section's PRs are to be reviewed in (see
	-- section_rankings.go): one row per section, replaced whole. Additive,
	-- like AIResults.
	CREATE TABLE IF NOT EXISTS SectionRankings (
		section_name TEXT PRIMARY KEY,
		digest TEXT NOT NULL DEFAULT '',
		provider TEXT NOT NULL DEFAULT '',
		model TEXT NOT NULL DEFAULT '',
		ranking_json TEXT NOT NULL DEFAULT '[]',
		ranked_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS DiffFileOrderingCache (
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		sha TEXT NOT NULL,
		ordering_json TEXT NOT NULL,
		review_ease TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(pr_number, repo, sha)
	);

	CREATE TABLE IF NOT EXISTS Worktrees (
		id INTEGER PRIMARY KEY,
		pr_number INTEGER NOT NULL,
		repo TEXT NOT NULL,
		owner TEXT NOT NULL,
		path TEXT NOT NULL,
		branch TEXT NOT NULL,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(pr_number, repo, owner)
	);

	CREATE INDEX IF NOT EXISTS idx_items_section ON items(section_id);
	CREATE INDEX IF NOT EXISTS idx_items_identifier ON items(identifier);
	CREATE INDEX IF NOT EXISTS idx_pullrequests_lookup ON PullRequests(pr_number, repo, latest_sha);
	CREATE INDEX IF NOT EXISTS idx_prcomments_lookup ON PRComments(pr_number, repo);
	CREATE INDEX IF NOT EXISTS idx_prcommits_lookup ON PRCommits(pr_number, repo);
	CREATE INDEX IF NOT EXISTS idx_localcomments_pr ON LocalComment(owner, repo, number);
	CREATE INDEX IF NOT EXISTS idx_plugin_results_pr ON PluginResults(owner, repo, pr_number);
	CREATE INDEX IF NOT EXISTS idx_prreviews_lookup ON PRReviews(pr_number, repo);

	CREATE TABLE IF NOT EXISTS WorkflowCycleLog (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		completed_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS WorkflowActionLog (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		workflow_name TEXT NOT NULL DEFAULT '',
		action TEXT NOT NULL DEFAULT '',
		owner TEXT NOT NULL DEFAULT '',
		repo TEXT NOT NULL DEFAULT '',
		pr_number INTEGER NOT NULL DEFAULT 0,
		sha TEXT NOT NULL DEFAULT '',
		fields_written TEXT NOT NULL DEFAULT '',
		section_name TEXT NOT NULL DEFAULT '',
		detail TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS APICallStats (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		recorded_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		pr_list INTEGER NOT NULL DEFAULT 0,
		pr_specific INTEGER NOT NULL DEFAULT 0,
		comments INTEGER NOT NULL DEFAULT 0,
		issue_comments INTEGER NOT NULL DEFAULT 0,
		ci_status INTEGER NOT NULL DEFAULT 0,
		diff INTEGER NOT NULL DEFAULT 0,
		reviews INTEGER NOT NULL DEFAULT 0,
		combined_status INTEGER NOT NULL DEFAULT 0,
		check_runs INTEGER NOT NULL DEFAULT 0,
		commits INTEGER NOT NULL DEFAULT 0,
		review_threads INTEGER NOT NULL DEFAULT 0,
		team_reviews INTEGER NOT NULL DEFAULT 0,
		reactions INTEGER NOT NULL DEFAULT 0,
		total INTEGER NOT NULL DEFAULT 0,
		mode TEXT NOT NULL DEFAULT '',
		requests INTEGER NOT NULL DEFAULT -1,
		not_modified INTEGER NOT NULL DEFAULT -1,
		search_requests INTEGER NOT NULL DEFAULT -1,
		graphql_requests INTEGER NOT NULL DEFAULT -1,
		webhook_deliveries INTEGER NOT NULL DEFAULT 0,
		webhook_api_calls INTEGER NOT NULL DEFAULT 0,
		graphql_remaining INTEGER NOT NULL DEFAULT -1,
		graphql_limit INTEGER NOT NULL DEFAULT -1
	);

	CREATE INDEX IF NOT EXISTS idx_apicallstats_recorded ON APICallStats(recorded_at);

	-- Review chats with a local agent (see chat.go): one row per conversation,
	-- and its messages in order. Additive, like AIResults.
	CREATE TABLE IF NOT EXISTS ChatSessions (
		id TEXT PRIMARY KEY,
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		backend TEXT NOT NULL,
		model TEXT NOT NULL DEFAULT '',
		backend_session_id TEXT NOT NULL DEFAULT '',
		head_sha TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		cost_usd REAL NOT NULL DEFAULT 0,
		forked_from TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE INDEX IF NOT EXISTS idx_chat_sessions_pr ON ChatSessions(owner, repo, pr_number);

	CREATE TABLE IF NOT EXISTS ChatMessages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id TEXT NOT NULL REFERENCES ChatSessions(id) ON DELETE CASCADE,
		role TEXT NOT NULL,
		content TEXT NOT NULL DEFAULT '',
		meta TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	CREATE INDEX IF NOT EXISTS idx_chat_messages_session ON ChatMessages(session_id, id);

	-- PRs pinned by the reviewer so they always appear in the "pinned" section
	-- at the top of the review list, whether or not any workflow lists them
	-- (see pinned_prs.go). Additive, like AIResults.
	CREATE TABLE IF NOT EXISTS PinnedPRs (
		owner TEXT NOT NULL COLLATE NOCASE,
		repo TEXT NOT NULL COLLATE NOCASE,
		pr_number INTEGER NOT NULL,
		pinned_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(owner, repo, pr_number)
	);

	-- PRs someone put into a section by name (crs -add-pr), which stay there
	-- whether or not one of its workflows lists them, and the queue a running
	-- server takes those commands from (see section_prs.go).
	CREATE TABLE IF NOT EXISTS SectionPRs (
		section_name TEXT NOT NULL,
		owner TEXT NOT NULL COLLATE NOCASE,
		repo TEXT NOT NULL COLLATE NOCASE,
		pr_number INTEGER NOT NULL,
		added_at TEXT NOT NULL,
		draft INTEGER NOT NULL DEFAULT 0,
		UNIQUE(section_name, owner, repo, pr_number)
	);
	CREATE TABLE IF NOT EXISTS SectionPRRequests (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		action TEXT NOT NULL,
		section_name TEXT NOT NULL,
		owner TEXT NOT NULL COLLATE NOCASE,
		repo TEXT NOT NULL COLLATE NOCASE,
		pr_number INTEGER NOT NULL,
		requested_at TEXT NOT NULL,
		claimed_at TEXT NOT NULL DEFAULT '',
		finished_at TEXT NOT NULL DEFAULT '',
		failed INTEGER NOT NULL DEFAULT 0,
		message TEXT NOT NULL DEFAULT ''
	);
	`

	_, err := db.conn.Exec(schema)
	if err != nil {
		return err
	}

	// Migration: Add PR columns to LocalComment table if they don't exist
	// Check if owner column exists by querying pragma_table_info
	var count int
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('LocalComment') WHERE name='owner'").Scan(&count)
	if err == nil && count == 0 {
		// Add the new columns (Legacy migration code kept for completeness)
		_, err = db.conn.Exec("ALTER TABLE LocalComment ADD COLUMN owner TEXT DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding owner column to LocalComment (may already exist)", "error", err)
		}
		_, err = db.conn.Exec("ALTER TABLE LocalComment ADD COLUMN repo TEXT DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding repo column to LocalComment (may already exist)", "error", err)
		}
		_, err = db.conn.Exec("ALTER TABLE LocalComment ADD COLUMN number INTEGER DEFAULT 0")
		if err != nil {
			slog.Warn("Error adding number column to LocalComment (may already exist)", "error", err)
		}
		// Update existing rows that might have NULL values
		_, err = db.conn.Exec("UPDATE LocalComment SET owner = '' WHERE owner IS NULL")
		if err != nil {
			slog.Warn("Error updating owner defaults", "error", err)
		}
		_, err = db.conn.Exec("UPDATE LocalComment SET repo = '' WHERE repo IS NULL")
		if err != nil {
			slog.Warn("Error updating repo defaults", "error", err)
		}
		_, err = db.conn.Exec("UPDATE LocalComment SET number = 0 WHERE number IS NULL")
		if err != nil {
			slog.Warn("Error updating number defaults", "error", err)
		}
	}

	// Migration: Add reply_to_id column
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('LocalComment') WHERE name='reply_to_id'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE LocalComment ADD COLUMN reply_to_id INTEGER DEFAULT NULL")
		if err != nil {
			slog.Warn("Error adding reply_to_id column to LocalComment", "error", err)
		}
	}

	// Migration: Add head_sha column to LocalComment
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('LocalComment') WHERE name='head_sha'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE LocalComment ADD COLUMN head_sha TEXT NOT NULL DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding head_sha column to LocalComment", "error", err)
		}
	}

	// Migration: Add status/sha columns to PluginResults if they don't exist.
	// Guard with table existence check: pragma_table_info returns 0 rows for
	// non-existent tables (no error), which would incorrectly trigger ALTER TABLE.
	var pluginResultsExists int
	_ = db.conn.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='PluginResults'").Scan(&pluginResultsExists)
	if pluginResultsExists > 0 {
		err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('PluginResults') WHERE name='status'").Scan(&count)
		if err == nil && count == 0 {
			_, err = db.conn.Exec("ALTER TABLE PluginResults ADD COLUMN status TEXT DEFAULT 'success'")
			if err != nil {
				slog.Warn("Error adding status column to PluginResults", "error", err)
			}
		}
		err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('PluginResults') WHERE name='sha'").Scan(&count)
		if err == nil && count == 0 {
			_, err = db.conn.Exec("ALTER TABLE PluginResults ADD COLUMN sha TEXT DEFAULT ''")
			if err != nil {
				slog.Warn("Error adding sha column to PluginResults", "error", err)
			}
		}
		// The call type of the run that wrote the row. Rows written before
		// it existed keep '': not known to be an automatic run.
		err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('PluginResults') WHERE name='call_type'").Scan(&count)
		if err == nil && count == 0 {
			_, err = db.conn.Exec("ALTER TABLE PluginResults ADD COLUMN call_type TEXT DEFAULT ''")
			if err != nil {
				slog.Warn("Error adding call_type column to PluginResults", "error", err)
			}
		}
	}
	// Migration: Add review_ease column to DiffFileOrderingCache if it doesn't
	// exist. Same table-existence guard as the PluginResults migration above.
	var orderingCacheExists int
	_ = db.conn.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='DiffFileOrderingCache'").Scan(&orderingCacheExists)
	if orderingCacheExists > 0 {
		err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('DiffFileOrderingCache') WHERE name='review_ease'").Scan(&count)
		if err == nil && count == 0 {
			_, err = db.conn.Exec("ALTER TABLE DiffFileOrderingCache ADD COLUMN review_ease TEXT NOT NULL DEFAULT ''")
			if err != nil {
				slog.Warn("Error adding review_ease column to DiffFileOrderingCache", "error", err)
			}
		}
	}
	// Migration: Add ttl column to items if it doesn't exist
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('items') WHERE name='ttl'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE items ADD COLUMN ttl INTEGER DEFAULT 0")
		if err != nil {
			slog.Warn("Error adding ttl column to items", "error", err)
		}
	}

	// Migration: Add priority column to sections if it doesn't exist
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('sections') WHERE name='priority'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE sections ADD COLUMN priority INTEGER DEFAULT 0")
		if err != nil {
			slog.Warn("Error adding priority column to sections", "error", err)
		}
	}

	// Migration: Add created_at column to items if it doesn't exist
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('items') WHERE name='created_at'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE items ADD COLUMN created_at TIMESTAMP DEFAULT NULL")
		if err != nil {
			slog.Warn("Error adding created_at column to items", "error", err)
		}
	}

	// Migration: Add release_status column to PRMetadataCache if it doesn't exist
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('PRMetadataCache') WHERE name='release_status'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE PRMetadataCache ADD COLUMN release_status TEXT DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding release_status column to PRMetadataCache", "error", err)
		}
	}

	// Migration: Add version column to PRFilteredDiffs if it doesn't exist.
	// The rows already there read as version 0, which the server computes
	// again.
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('PRFilteredDiffs') WHERE name='version'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE PRFilteredDiffs ADD COLUMN version INTEGER NOT NULL DEFAULT 0")
		if err != nil {
			slog.Warn("Error adding version column to PRFilteredDiffs", "error", err)
		}
	}

	// Migration: Add base_sha column to PullRequests if it doesn't exist
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('PullRequests') WHERE name='base_sha'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE PullRequests ADD COLUMN base_sha TEXT DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding base_sha column to PullRequests", "error", err)
		}
	}

	// Migration: Add workflows column to items if it doesn't exist
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('items') WHERE name='workflows'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE items ADD COLUMN workflows TEXT NOT NULL DEFAULT '[]'")
		if err != nil {
			slog.Warn("Error adding workflows column to items", "error", err)
		}
	}

	// Migration: Add rate limit columns to APICallStats
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('APICallStats') WHERE name='rate_limit_remaining'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE APICallStats ADD COLUMN rate_limit_remaining INTEGER NOT NULL DEFAULT -1")
		if err != nil {
			slog.Warn("Error adding rate_limit_remaining column to APICallStats", "error", err)
		}
		_, err = db.conn.Exec("ALTER TABLE APICallStats ADD COLUMN rate_limit_limit INTEGER NOT NULL DEFAULT -1")
		if err != nil {
			slog.Warn("Error adding rate_limit_limit column to APICallStats", "error", err)
		}
		_, err = db.conn.Exec("ALTER TABLE APICallStats ADD COLUMN rate_limit_reset_at TEXT NOT NULL DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding rate_limit_reset_at column to APICallStats", "error", err)
		}
	}

	// Migration: Add the review_threads counter to APICallStats. Review-thread
	// resolution is a GraphQL call — charged to GraphQL's budget rather than
	// REST's, but a call all the same — so it is counted alongside the others.
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('APICallStats') WHERE name='review_threads'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE APICallStats ADD COLUMN review_threads INTEGER NOT NULL DEFAULT 0")
		if err != nil {
			slog.Warn("Error adding review_threads column to APICallStats", "error", err)
		}
	}

	// Migration: Add the team_reviews counter to APICallStats. Same story as
	// review_threads — the review-request history behind the required-team
	// chips is a fetch of its own.
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('APICallStats') WHERE name='team_reviews'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE APICallStats ADD COLUMN team_reviews INTEGER NOT NULL DEFAULT 0")
		if err != nil {
			slog.Warn("Error adding team_reviews column to APICallStats", "error", err)
		}
	}

	// Migration: Add forked_from to ChatSessions: the chat a session was
	// forked from (ForkChatSession), empty for one started afresh.
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('ChatSessions') WHERE name='forked_from'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE ChatSessions ADD COLUMN forked_from TEXT NOT NULL DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding forked_from column to ChatSessions", "error", err)
		}
	}

	// Migration: Add the reactions counter to APICallStats. Reactions are
	// another fetch of their own (the comment lists report per-emoji totals but
	// not who reacted), counted like review_threads and team_reviews.
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('APICallStats') WHERE name='reactions'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE APICallStats ADD COLUMN reactions INTEGER NOT NULL DEFAULT 0")
		if err != nil {
			slog.Warn("Error adding reactions column to APICallStats", "error", err)
		}
	}

	// Migration: Add pr_updated_at to PRTeamReviews (see GetPRTeamReviewsAsOf).
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('PRTeamReviews') WHERE name='pr_updated_at'").Scan(&count)
	if err == nil && count == 0 {
		_, err = db.conn.Exec("ALTER TABLE PRTeamReviews ADD COLUMN pr_updated_at TEXT NOT NULL DEFAULT ''")
		if err != nil {
			slog.Warn("Error adding pr_updated_at column to PRTeamReviews", "error", err)
		}
	}

	// Migration: whether a PR put into a section by name was a draft then
	err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('SectionPRs') WHERE name='draft'").Scan(&count)
	if err == nil && count == 0 {
		if _, err = db.conn.Exec("ALTER TABLE SectionPRs ADD COLUMN draft INTEGER NOT NULL DEFAULT 0"); err != nil {
			slog.Warn("Error adding column to SectionPRs", "column", "draft", "error", err)
		}
	}

	// Migration: what a cycle's row says beyond its per-type counts — which
	// kind of cycle it was, and what went out on the wire since the row before
	// (see APICallStatsRow). -1 marks a row written before these existed.
	apiCallStatsColumns := []struct {
		name string
		ddl  string
	}{
		{"mode", "ALTER TABLE APICallStats ADD COLUMN mode TEXT NOT NULL DEFAULT ''"},
		{"requests", "ALTER TABLE APICallStats ADD COLUMN requests INTEGER NOT NULL DEFAULT -1"},
		{"not_modified", "ALTER TABLE APICallStats ADD COLUMN not_modified INTEGER NOT NULL DEFAULT -1"},
		{"search_requests", "ALTER TABLE APICallStats ADD COLUMN search_requests INTEGER NOT NULL DEFAULT -1"},
		{"graphql_requests", "ALTER TABLE APICallStats ADD COLUMN graphql_requests INTEGER NOT NULL DEFAULT -1"},
		{"webhook_deliveries", "ALTER TABLE APICallStats ADD COLUMN webhook_deliveries INTEGER NOT NULL DEFAULT 0"},
		{"webhook_api_calls", "ALTER TABLE APICallStats ADD COLUMN webhook_api_calls INTEGER NOT NULL DEFAULT 0"},
		{"graphql_remaining", "ALTER TABLE APICallStats ADD COLUMN graphql_remaining INTEGER NOT NULL DEFAULT -1"},
		{"graphql_limit", "ALTER TABLE APICallStats ADD COLUMN graphql_limit INTEGER NOT NULL DEFAULT -1"},
	}
	for _, col := range apiCallStatsColumns {
		err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('APICallStats') WHERE name=?", col.name).Scan(&count)
		if err == nil && count == 0 {
			if _, err = db.conn.Exec(col.ddl); err != nil {
				slog.Warn("Error adding column to APICallStats", "column", col.name, "error", err)
			}
		}
	}

	// Migration: bring an existing WorkflowActionLog up to the current column
	// set. The CREATE TABLE above only fires for fresh databases, so a table
	// written by an earlier version of this schema keeps whatever columns it had.
	// Same table-existence guard as the migrations above: pragma_table_info
	// returns 0 rows for a missing table, which would otherwise trigger ALTERs
	// against a table that does not exist.
	var workflowActionLogExists int
	_ = db.conn.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='WorkflowActionLog'").Scan(&workflowActionLogExists)
	if workflowActionLogExists > 0 {
		workflowActionLogColumns := []struct {
			name string
			ddl  string
		}{
			{"workflow_name", "ALTER TABLE WorkflowActionLog ADD COLUMN workflow_name TEXT NOT NULL DEFAULT ''"},
			{"action", "ALTER TABLE WorkflowActionLog ADD COLUMN action TEXT NOT NULL DEFAULT ''"},
			{"owner", "ALTER TABLE WorkflowActionLog ADD COLUMN owner TEXT NOT NULL DEFAULT ''"},
			{"repo", "ALTER TABLE WorkflowActionLog ADD COLUMN repo TEXT NOT NULL DEFAULT ''"},
			{"pr_number", "ALTER TABLE WorkflowActionLog ADD COLUMN pr_number INTEGER NOT NULL DEFAULT 0"},
			{"sha", "ALTER TABLE WorkflowActionLog ADD COLUMN sha TEXT NOT NULL DEFAULT ''"},
			{"fields_written", "ALTER TABLE WorkflowActionLog ADD COLUMN fields_written TEXT NOT NULL DEFAULT ''"},
			{"section_name", "ALTER TABLE WorkflowActionLog ADD COLUMN section_name TEXT NOT NULL DEFAULT ''"},
			{"detail", "ALTER TABLE WorkflowActionLog ADD COLUMN detail TEXT NOT NULL DEFAULT ''"},
			// SQLite refuses to ADD COLUMN with a non-constant default, so the
			// migrated column defaults to empty rather than CURRENT_TIMESTAMP.
			// LogWorkflowAction always writes created_at explicitly, so nothing
			// depends on the column default.
			{"created_at", "ALTER TABLE WorkflowActionLog ADD COLUMN created_at TIMESTAMP NOT NULL DEFAULT ''"},
		}
		for _, col := range workflowActionLogColumns {
			err = db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('WorkflowActionLog') WHERE name=?", col.name).Scan(&count)
			if err == nil && count == 0 {
				if _, err = db.conn.Exec(col.ddl); err != nil {
					slog.Warn("Error adding column to WorkflowActionLog", "column", col.name, "error", err)
				}
			}
		}

		// Indexed after the column migration, not in the schema block above: on a
		// legacy table missing these columns, indexing them up front fails the
		// whole schema statement and takes NewDB down with it.
		indexes := []string{
			"CREATE INDEX IF NOT EXISTS idx_workflow_action_log_pr ON WorkflowActionLog(owner, repo, pr_number, id DESC)",
			"CREATE INDEX IF NOT EXISTS idx_workflow_action_log_created ON WorkflowActionLog(created_at)",
		}
		for _, idx := range indexes {
			if _, err = db.conn.Exec(idx); err != nil {
				slog.Warn("Error creating WorkflowActionLog index", "error", err)
			}
		}
	}

	db.backfillItemCreatedAt(workflowActionLogExists > 0)

	return nil
}

// backfillItemCreatedAt stamps the items written before UpsertItemWithWorkflow
// recorded created_at (the column was migrated in without a default, so every
// such row is NULL and was read back as the current time). The best record of
// when one entered its section is the earliest WorkflowActionLog row for the PR
// in that section, else for the PR at all; an item with neither is stamped
// now, so it at least ages from here on. A no-op once no row is NULL.
func (db *DB) backfillItemCreatedAt(haveActionLog bool) {
	now := time.Now().UTC().Format(sqliteTimeLayout)
	query := `UPDATE items SET created_at = ? WHERE created_at IS NULL OR created_at = ''`
	if haveActionLog {
		query = `UPDATE items SET created_at = COALESCE(
			(SELECT MIN(l.created_at) FROM WorkflowActionLog l JOIN sections s ON s.id = items.section_id
			 WHERE l.owner || '/' || l.repo || '-' || l.pr_number = items.identifier COLLATE NOCASE
			   AND l.section_name = s.section_name AND l.created_at != ''),
			(SELECT MIN(l.created_at) FROM WorkflowActionLog l
			 WHERE l.owner || '/' || l.repo || '-' || l.pr_number = items.identifier COLLATE NOCASE
			   AND l.created_at != ''),
			?)
		WHERE created_at IS NULL OR created_at = ''`
	}
	res, err := db.conn.Exec(query, now)
	if err != nil {
		slog.Warn("Error backfilling items.created_at", "error", err)
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		slog.Info("Backfilled items.created_at", "items", n)
	}
}

func (db *DB) AddWorktree(prNumber int, repo, owner, path, branch string) error {
	_, err := db.conn.Exec(
		`INSERT INTO Worktrees (pr_number, repo, owner, path, branch)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(pr_number, repo, owner) DO UPDATE SET
			path = excluded.path,
			branch = excluded.branch,
			created_at = CURRENT_TIMESTAMP`,
		prNumber, repo, owner, path, branch,
	)
	return err
}

func (db *DB) GetWorktree(prNumber int, repo, owner string) (string, error) {
	var path string
	err := db.conn.QueryRow(
		"SELECT path FROM Worktrees WHERE pr_number = ? AND repo = ? AND owner = ?",
		prNumber, repo, owner,
	).Scan(&path)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return path, nil
}

func (db *DB) RemoveWorktreeRecord(prNumber int, repo, owner string) error {
	_, err := db.conn.Exec(
		"DELETE FROM Worktrees WHERE pr_number = ? AND repo = ? AND owner = ?",
		prNumber, repo, owner,
	)
	return err
}

// UpsertPluginResult writes a plugin's result for a PR at sha, along with the
// call type of the run that produced it (automatic, explicit or rerun), and
// reports whether it wrote the row. An automatic run's write never replaces a
// result for the same head from a run someone asked for (explicit or rerun),
// pending or finished: the two can overlap when a section that always runs the
// plugin takes over from the automatic run it got before joining the section.
// Checked and written in one statement, like MarkPluginDeferred.
func (db *DB) UpsertPluginResult(owner, repo string, prNumber int, pluginName, result, status, sha, callType string) (bool, error) {
	res, err := db.conn.Exec(
		`INSERT INTO PluginResults (owner, repo, pr_number, plugin_name, result, status, sha, call_type, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(owner, repo, pr_number, plugin_name) DO UPDATE SET
			result = excluded.result,
			status = excluded.status,
			sha = excluded.sha,
			call_type = excluded.call_type,
			updated_at = excluded.updated_at
		 WHERE NOT (excluded.call_type = 'automatic'
			AND PluginResults.sha = excluded.sha
			AND PluginResults.call_type IN ('explicit', 'rerun'))`,
		owner, repo, prNumber, pluginName, result, status, sha, callType,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

type PluginResult struct {
	Result string `json:"result"`
	Status string `json:"status"`
}

func (db *DB) GetPluginResults(owner, repo string, prNumber int) (map[string]PluginResult, error) {
	rows, err := db.conn.Query(
		"SELECT plugin_name, result, status FROM PluginResults WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make(map[string]PluginResult)
	for rows.Next() {
		var name, content, status string
		// Handle potential NULL status for very old records if migration failed somewhat, though we set default.
		// Actually, Scan handles basic types.
		if err := rows.Scan(&name, &content, &status); err != nil {
			return nil, err
		}
		results[name] = PluginResult{
			Result: content,
			Status: status,
		}
	}
	return results, nil
}

// PluginResultRow is a stored plugin result with what it was computed for.
type PluginResultRow struct {
	Result string
	Status string
	// SHA is the head SHA the result is for, and CallType the call type of
	// the run that wrote it (empty for a row written before call types were).
	SHA      string
	CallType string
	// UpdatedAt is when the row was written: for a "pending" row, when its
	// run started, or when a poll last rewrote it. Zero when unknown.
	UpdatedAt time.Time
	// Stamp is updated_at as stored. A poll's write requires the stamp it
	// last saw (ReplacePolledPluginResult), so that two polls of one result
	// can't both go on.
	Stamp string
}

// pluginResultRowColumns reads updated_at as an expression, which the driver
// hands back as the stored text rather than converting it to a time: Stamp
// has to be exactly what a write compares against.
const pluginResultRowColumns = `COALESCE(result, ''), ` + pluginResultKeyColumns

// pluginResultStateColumns are the same with the result of a pending row only.
const pluginResultStateColumns = `CASE WHEN status = 'pending' THEN COALESCE(result, '') ELSE '' END, ` + pluginResultKeyColumns

const pluginResultKeyColumns = `COALESCE(status, ''), COALESCE(sha, ''), COALESCE(call_type, ''), COALESCE(updated_at, '')`

func scanPluginResultRow(s interface{ Scan(...any) error }, dest ...any) (PluginResultRow, error) {
	var row PluginResultRow
	if err := s.Scan(append(dest, &row.Result, &row.Status, &row.SHA, &row.CallType, &row.Stamp)...); err != nil {
		return PluginResultRow{}, err
	}
	row.UpdatedAt = parseSQLiteTime(row.Stamp)
	return row, nil
}

// GetPluginResultRows returns every plugin's stored result for a PR, keyed by
// plugin name, with the head SHA and call type of each.
func (db *DB) GetPluginResultRows(owner, repo string, prNumber int) (map[string]PluginResultRow, error) {
	return db.pluginResultRows(pluginResultRowColumns, owner, repo, prNumber)
}

// GetPluginResultStates is GetPluginResultRows for a caller that only asks
// where each result stands: a finished one comes without its Result, which can
// run to many kilobytes. A pending row keeps it, since that says whether the
// row is a run's own or an intermediate response.
func (db *DB) GetPluginResultStates(owner, repo string, prNumber int) (map[string]PluginResultRow, error) {
	return db.pluginResultRows(pluginResultStateColumns, owner, repo, prNumber)
}

// pluginResultRows reads the rows of a PR's plugin results, as
// scanPluginResultRow takes them: columns is pluginResultRowColumns or
// pluginResultStateColumns.
func (db *DB) pluginResultRows(columns, owner, repo string, prNumber int) (map[string]PluginResultRow, error) {
	rows, err := db.conn.Query(
		`SELECT plugin_name, `+columns+`
		 FROM PluginResults WHERE owner = ? AND repo = ? AND pr_number = ?`,
		owner, repo, prNumber,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	results := make(map[string]PluginResultRow)
	for rows.Next() {
		var name string
		row, err := scanPluginResultRow(rows, &name)
		if err != nil {
			return nil, err
		}
		results[name] = row
	}
	return results, rows.Err()
}

// GetPluginResultRow returns one plugin's stored result for a PR. ok is false
// when there is none.
func (db *DB) GetPluginResultRow(owner, repo string, prNumber int, pluginName string) (row PluginResultRow, ok bool, err error) {
	row, err = scanPluginResultRow(db.conn.QueryRow(
		`SELECT `+pluginResultRowColumns+`
		 FROM PluginResults WHERE owner = ? AND repo = ? AND pr_number = ? AND plugin_name = ?`,
		owner, repo, prNumber, pluginName,
	))
	if err == sql.ErrNoRows {
		return PluginResultRow{}, false, nil
	}
	if err != nil {
		return PluginResultRow{}, false, err
	}
	return row, true, nil
}

// GetPluginResultState retrieves the SHA a plugin's stored result is for, its
// status and the call type of the run that wrote it, all empty when there is
// none. A row written before call types were stored has an empty call type.
func (db *DB) GetPluginResultState(owner, repo string, prNumber int, pluginName string) (sha, status, callType string, err error) {
	err = db.conn.QueryRow(
		"SELECT sha, COALESCE(status, ''), COALESCE(call_type, '') FROM PluginResults WHERE owner = ? AND repo = ? AND pr_number = ? AND plugin_name = ?",
		owner, repo, prNumber, pluginName,
	).Scan(&sha, &status, &callType)
	if err == sql.ErrNoRows {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", err
	}
	return sha, status, callType, nil
}

// MarkPluginDeferred records the "deferred" placeholder for a plugin nobody
// has asked to run at sha, unless a result for sha is already stored: a run
// someone asked for (or one still going) is kept. Checked and written in one
// statement, so a run that starts meanwhile isn't overwritten. It reports
// whether it wrote the row.
func (db *DB) MarkPluginDeferred(owner, repo string, prNumber int, pluginName, sha string) (bool, error) {
	res, err := db.conn.Exec(
		`INSERT INTO PluginResults (owner, repo, pr_number, plugin_name, result, status, sha, call_type, updated_at)
		 VALUES (?, ?, ?, ?, '', 'deferred', ?, '', CURRENT_TIMESTAMP)
		 ON CONFLICT(owner, repo, pr_number, plugin_name) DO UPDATE SET
			result = excluded.result,
			status = excluded.status,
			sha = excluded.sha,
			call_type = excluded.call_type,
			updated_at = excluded.updated_at
		 WHERE PluginResults.sha != excluded.sha`,
		owner, repo, prNumber, pluginName, sha,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReplacePolledPluginResult replaces the intermediate result a poll follows
// with what the poll answered. The followed result is prev, stored pending at
// sha by a run of callType and last written at prevStamp (PluginResultRow's
// Stamp). It reports whether it wrote, and the stamp it wrote. Answering prev
// again still rewrites the row with a new stamp, so updated_at says the poll
// is alive, and a second poll of the same result (another crs process's,
// which read the old stamp) finds the row moved on and stops.
//
// Nothing is written once the row is no longer that result: a rerun cleared
// it, a run at another head or one someone asked for replaced it, or another
// poll rewrote it. Checked and written in one statement.
func (db *DB) ReplacePolledPluginResult(owner, repo string, prNumber int, pluginName, sha, callType, prev, prevStamp, result, status string) (stamp string, written bool, err error) {
	// Finer than CURRENT_TIMESTAMP's seconds, so two polls' writes don't
	// share a stamp, and in a form parseSQLiteTime reads.
	stamp = time.Now().UTC().Format("2006-01-02 15:04:05.000000")
	res, err := db.conn.Exec(
		`UPDATE PluginResults SET result = ?, status = ?, updated_at = ?
		 WHERE owner = ? AND repo = ? AND pr_number = ? AND plugin_name = ?
			AND sha = ? AND status = 'pending' AND COALESCE(call_type, '') = ? AND result = ?
			AND COALESCE(updated_at, '') = ?`,
		result, status, stamp, owner, repo, prNumber, pluginName, sha, callType, prev, prevStamp,
	)
	if err != nil {
		return "", false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return "", false, err
	}
	return stamp, true, nil
}

// StoredPluginResult is a stored plugin result with the PR and plugin it is
// for.
type StoredPluginResult struct {
	Owner    string
	Repo     string
	PRNumber int
	Plugin   string
	PluginResultRow
}

// PendingPluginResults returns every plugin result stored as pending, across
// PRs: runs in progress, and the intermediate results the server polls
// plugins about.
func (db *DB) PendingPluginResults() ([]StoredPluginResult, error) {
	rows, err := db.conn.Query(
		`SELECT owner, repo, pr_number, plugin_name, ` + pluginResultRowColumns + `
		 FROM PluginResults WHERE status = 'pending'`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []StoredPluginResult
	for rows.Next() {
		var r StoredPluginResult
		row, err := scanPluginResultRow(rows, &r.Owner, &r.Repo, &r.PRNumber, &r.Plugin)
		if err != nil {
			return nil, err
		}
		r.PluginResultRow = row
		results = append(results, r)
	}
	return results, rows.Err()
}

// DeletePluginResultsForPR clears plugin results for a PR to force rerun
// If pluginName is empty, all plugin results for the PR are deleted
func (db *DB) DeletePluginResultsForPR(owner, repo string, prNumber int, pluginName string) error {
	if pluginName == "" {
		// Delete all plugin results for this PR
		_, err := db.conn.Exec(
			"DELETE FROM PluginResults WHERE owner = ? AND repo = ? AND pr_number = ?",
			owner, repo, prNumber,
		)
		return err
	}
	// Delete specific plugin result
	_, err := db.conn.Exec(
		"DELETE FROM PluginResults WHERE owner = ? AND repo = ? AND pr_number = ? AND plugin_name = ?",
		owner, repo, prNumber, pluginName,
	)
	return err
}

// DiffFileOrderingCache holds the diff file orderings and review-ease ratings
// computed before those were AI features, whose results now live in AIResults.
// The server no longer writes it; it reads it so the values computed before
// the move keep showing.

// GetDiffFileOrdering retrieves a cached LLM diff file ordering for a PR SHA.
// It returns an empty string (no error) when there is no cached entry.
func (db *DB) GetDiffFileOrdering(prNumber int, repo, sha string) (string, error) {
	var orderingJSON string
	err := db.conn.QueryRow(
		"SELECT ordering_json FROM DiffFileOrderingCache WHERE pr_number = ? AND repo = ? AND sha = ?",
		prNumber, repo, sha,
	).Scan(&orderingJSON)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return orderingJSON, nil
}

// UpsertDiffFileOrdering stores an LLM diff file ordering keyed by PR SHA. The
// server no longer calls it; tests use it to stand in for a database written
// before file-ordering was an AI feature.
func (db *DB) UpsertDiffFileOrdering(prNumber int, repo, sha, orderingJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO DiffFileOrderingCache (pr_number, repo, sha, ordering_json, updated_at)
		 VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(pr_number, repo, sha) DO UPDATE SET
			ordering_json = excluded.ordering_json,
			updated_at = excluded.updated_at`,
		prNumber, repo, sha, orderingJSON,
	)
	return err
}

// GetLatestReviewEase returns the most recently stored review-ease rating for
// a PR across all of its SHAs, so callers that don't know the current head SHA
// (and PRs whose newest revision hasn't been rated yet) still get the latest
// known rating. Returns an empty string (no error) when no rating is stored.
func (db *DB) GetLatestReviewEase(prNumber int, repo string) (string, error) {
	var ease string
	err := db.conn.QueryRow(
		`SELECT review_ease FROM DiffFileOrderingCache
		 WHERE pr_number = ? AND repo = ? AND review_ease != ''
		 ORDER BY updated_at DESC LIMIT 1`,
		prNumber, repo,
	).Scan(&ease)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return ease, nil
}

// UpsertReviewEase stores an LLM review-ease rating keyed by PR SHA, leaving
// any cached file ordering for the same SHA untouched. Like
// UpsertDiffFileOrdering, only tests call it now.
func (db *DB) UpsertReviewEase(prNumber int, repo, sha, ease string) error {
	_, err := db.conn.Exec(
		`INSERT INTO DiffFileOrderingCache (pr_number, repo, sha, ordering_json, review_ease, updated_at)
		 VALUES (?, ?, ?, '', ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(pr_number, repo, sha) DO UPDATE SET
			review_ease = excluded.review_ease,
			updated_at = excluded.updated_at`,
		prNumber, repo, sha, ease,
	)
	return err
}

func (db *DB) GetOrCreateSection(sectionName string, priority int) (*Section, error) {
	var section Section
	err := db.conn.QueryRow(
		"SELECT id, section_name, priority FROM sections WHERE section_name = ?",
		sectionName,
	).Scan(&section.ID, &section.SectionName, &section.Priority)

	if err == sql.ErrNoRows {
		result, err := db.conn.Exec(
			"INSERT INTO sections (section_name, priority) VALUES (?, ?)",
			sectionName, priority,
		)
		if err != nil {
			return nil, err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}
		slog.Info("Created new section", "section", sectionName, "id", id)
		section = Section{
			ID:          id,
			SectionName: sectionName,
			Priority:    priority,
		}
		return &section, nil
	} else if err != nil {
		return nil, err
	}

	// If priority changed, update it
	if section.Priority != priority {
		_, err := db.conn.Exec("UPDATE sections SET priority = ? WHERE id = ?", priority, section.ID)
		if err != nil {
			slog.Warn("Failed to update section priority", "section", sectionName, "error", err)
		} else {
			section.Priority = priority
		}
	}

	return &section, nil
}

func (db *DB) GetSection(sectionName string) (*Section, error) {
	var section Section
	err := db.conn.QueryRow(
		"SELECT id, section_name, priority FROM sections WHERE section_name = ?",
		sectionName,
	).Scan(&section.ID, &section.SectionName, &section.Priority)

	if err != nil {
		return nil, err
	}
	return &section, nil
}

func (db *DB) GetAllSections() ([]*Section, error) {
	rows, err := db.conn.Query("SELECT id, section_name, priority FROM sections ORDER BY priority ASC, section_name ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sections []*Section
	for rows.Next() {
		var section Section
		if err := rows.Scan(&section.ID, &section.SectionName, &section.Priority); err != nil {
			return nil, err
		}
		sections = append(sections, &section)
	}
	return sections, rows.Err()
}

func (db *DB) UpsertItem(sectionID int64, identifier, status, title string, details []string, tags []string, ttl int64) (*Item, error) {
	return db.UpsertItemWithWorkflow(sectionID, identifier, status, title, details, tags, ttl, "")
}

// UpsertItemWithWorkflow upserts an item and merges workflowName into the
// item's `workflows` ownership list. Pass an empty string to leave ownership
// unchanged (compatibility with callers that don't track workflow ownership).
func (db *DB) UpsertItemWithWorkflow(sectionID int64, identifier, status, title string, details []string, tags []string, ttl int64, workflowName string) (*Item, error) {
	detailsJSON, err := json.Marshal(details)
	if err != nil {
		return nil, err
	}

	tagsStr, err := encodeTags(tags)
	if err != nil {
		return nil, err
	}

	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Read current workflows list (if any) so we can merge in workflowName.
	var existingWorkflowsJSON string
	err = tx.QueryRow(
		"SELECT workflows FROM items WHERE section_id = ? AND identifier = ?",
		sectionID, identifier,
	).Scan(&existingWorkflowsJSON)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}

	workflows := decodeWorkflowList(existingWorkflowsJSON)
	if workflowName != "" && !containsString(workflows, workflowName) {
		workflows = append(workflows, workflowName)
	}
	workflowsJSON, err := json.Marshal(workflows)
	if err != nil {
		return nil, err
	}

	result, err := tx.Exec(
		// created_at is when the item entered the section: written on insert
		// only, never by the update branch, and explicitly because the migrated
		// column has no default.
		`INSERT INTO items (section_id, identifier, status, title, details_json, tags, ttl, workflows, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(section_id, identifier) DO UPDATE SET
			status = excluded.status,
			title = excluded.title,
			details_json = excluded.details_json,
			tags = excluded.tags,
			ttl = excluded.ttl,
			workflows = excluded.workflows`,
		sectionID, identifier, status, title, string(detailsJSON), tagsStr, ttl, string(workflowsJSON),
		time.Now().UTC().Format(sqliteTimeLayout),
	)
	if err != nil {
		return nil, err
	}

	id, err := result.LastInsertId()
	if err != nil || id == 0 {
		var existingID int64
		err := tx.QueryRow(
			"SELECT id FROM items WHERE section_id = ? AND identifier = ?",
			sectionID, identifier,
		).Scan(&existingID)
		if err != nil {
			return nil, err
		}
		id = existingID
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	item := &Item{
		ID:          id,
		SectionID:   sectionID,
		Identifier:  identifier,
		Status:      status,
		Title:       title,
		DetailsJSON: string(detailsJSON),
		Tags:        tagsStr,
		TTL:         ttl,
		Workflows:   string(workflowsJSON),
	}

	return item, nil
}

// RemoveWorkflowFromItem removes workflowName from the item's ownership list.
// The row is left in place even if the list becomes empty; PruneOrphanedItems
// is responsible for deleting items that no workflow maintains.
func (db *DB) RemoveWorkflowFromItem(sectionID int64, identifier, workflowName string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var workflowsJSON string
	err = tx.QueryRow(
		"SELECT workflows FROM items WHERE section_id = ? AND identifier = ?",
		sectionID, identifier,
	).Scan(&workflowsJSON)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}

	workflows := decodeWorkflowList(workflowsJSON)
	updated := workflows[:0]
	for _, w := range workflows {
		if w != workflowName {
			updated = append(updated, w)
		}
	}
	encoded, err := json.Marshal(updated)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(
		"UPDATE items SET workflows = ? WHERE section_id = ? AND identifier = ?",
		string(encoded), sectionID, identifier,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// ReleaseStaleWorkflowOwnership strips ownership entries that the running
// configuration no longer backs. ownedSections maps each configured workflow
// name to the section that workflow writes into; an entry survives only if the
// workflow is still configured AND still writes into the section the item lives
// in. Anything else is a leftover from a workflow that was deleted from the
// config or re-pointed at a different section.
//
// Without this, such an item is immortal: its owning workflow never runs again,
// so nothing ever expires it (the TTL sweep in ProcessPRsDB only looks at
// sections it is running against, and only at items it owns), and
// PruneOrphanedItems skips it because its ownership list is not empty. A dead
// name in the list also pins items in sections that are still live, since the
// list stays non-empty after the surviving workflows release their claims.
//
// Returns the number of items whose ownership list changed. Callers must not
// pass an empty map when the configuration merely failed to load: that releases
// every item in the database.
func (db *DB) ReleaseStaleWorkflowOwnership(ownedSections map[string]string) (int64, error) {
	return db.releaseStaleWorkflowOwnership(ownedSections, "")
}

// ReleaseStaleWorkflowOwnershipInSection is like ReleaseStaleWorkflowOwnership
// but only inspects items in sectionFilter, leaving every other section untouched.
func (db *DB) ReleaseStaleWorkflowOwnershipInSection(sectionFilter string, ownedSections map[string]string) (int64, error) {
	return db.releaseStaleWorkflowOwnership(ownedSections, sectionFilter)
}

func (db *DB) releaseStaleWorkflowOwnership(ownedSections map[string]string, sectionFilter string) (int64, error) {
	type ownershipUpdate struct {
		id        int64
		workflows string
	}

	// The read is scoped to its own function so the cursor is closed before the
	// updates run: SQLite does not want a write transaction opened underneath an
	// open read.
	collect := func() ([]ownershipUpdate, error) {
		var (
			rows *sql.Rows
			err  error
		)
		if sectionFilter != "" {
			rows, err = db.conn.Query(
				`SELECT i.id, COALESCE(i.workflows, '[]'), s.section_name
				 FROM items i JOIN sections s ON s.id = i.section_id
				 WHERE s.section_name = ?`,
				sectionFilter,
			)
		} else {
			rows, err = db.conn.Query(
				`SELECT i.id, COALESCE(i.workflows, '[]'), s.section_name
				 FROM items i JOIN sections s ON s.id = i.section_id`,
			)
		}
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		updates := []ownershipUpdate{}
		for rows.Next() {
			var id int64
			var workflowsJSON, sectionName string
			if err := rows.Scan(&id, &workflowsJSON, &sectionName); err != nil {
				return nil, err
			}
			owners := decodeWorkflowList(workflowsJSON)
			kept := make([]string, 0, len(owners))
			for _, owner := range owners {
				if section, configured := ownedSections[owner]; configured && section == sectionName {
					kept = append(kept, owner)
				}
			}
			if len(kept) == len(owners) {
				continue
			}
			encoded, err := json.Marshal(kept)
			if err != nil {
				return nil, err
			}
			updates = append(updates, ownershipUpdate{id: id, workflows: string(encoded)})
		}
		return updates, rows.Err()
	}

	updates, err := collect()
	if err != nil {
		return 0, err
	}
	if len(updates) == 0 {
		return 0, nil
	}

	tx, err := db.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	for _, update := range updates {
		if _, err := tx.Exec(
			"UPDATE items SET workflows = ? WHERE id = ?",
			update.workflows, update.id,
		); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int64(len(updates)), nil
}

// DeleteEmptySectionsNotIn deletes every section that holds no items and is not
// named in keep. Sections outlive the config otherwise: nothing removes the row
// when a workflow is deleted, and the renderer reads every section in the
// database, so a retired section keeps rendering as an empty heading. Configured
// sections are kept even when empty, since GetOrCreateSection would recreate
// them on the next cycle anyway.
func (db *DB) DeleteEmptySectionsNotIn(keep []string) (int64, error) {
	query := "DELETE FROM sections WHERE id NOT IN (SELECT section_id FROM items)"
	args := []any{}
	if len(keep) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",")
		query += " AND section_name NOT IN (" + placeholders + ")"
		for _, name := range keep {
			args = append(args, name)
		}
	}
	res, err := db.conn.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneOrphanedItems deletes every item whose workflow ownership list is
// empty. Returns the number of rows deleted.
func (db *DB) PruneOrphanedItems() (int64, error) {
	res, err := db.conn.Exec(
		`DELETE FROM items WHERE workflows = '' OR workflows = '[]' OR workflows IS NULL`,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func decodeWorkflowList(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func (db *DB) GetItem(sectionID int64, identifier string) (*Item, error) {
	var item Item
	err := db.conn.QueryRow(
		"SELECT id, section_id, identifier, status, title, details_json, tags, ttl, COALESCE(workflows, '[]') FROM items WHERE section_id = ? AND identifier = ?",
		sectionID, identifier,
	).Scan(&item.ID, &item.SectionID, &item.Identifier, &item.Status, &item.Title, &item.DetailsJSON, &item.Tags, &item.TTL, &item.Workflows)

	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (db *DB) GetItemsBySection(sectionID int64) ([]*Item, error) {
	rows, err := db.conn.Query(
		"SELECT id, section_id, identifier, status, title, details_json, tags, ttl, COALESCE(created_at, CURRENT_TIMESTAMP), COALESCE(workflows, '[]') FROM items WHERE section_id = ? ORDER BY id",
		sectionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*Item
	for rows.Next() {
		var item Item
		var createdAtStr string
		if err := rows.Scan(&item.ID, &item.SectionID, &item.Identifier, &item.Status, &item.Title, &item.DetailsJSON, &item.Tags, &item.TTL, &createdAtStr, &item.Workflows); err != nil {
			return nil, err
		}
		item.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", createdAtStr)
		items = append(items, &item)
	}
	return items, rows.Err()
}

// SectionsHoldingItem returns the names of the sections an item is in, where
// some workflow still claims it (what PruneOrphanedItems keeps). The identifier is matched regardless of case:
// a client may spell the owner and repo in lower case.
func (db *DB) SectionsHoldingItem(identifier string) ([]string, error) {
	rows, err := db.conn.Query(
		`SELECT s.section_name FROM items i JOIN sections s ON s.id = i.section_id
		 WHERE i.identifier = ? COLLATE NOCASE AND COALESCE(i.workflows, '') NOT IN ('', '[]')
		 ORDER BY s.section_name`,
		identifier,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sections []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		sections = append(sections, name)
	}
	return sections, rows.Err()
}

func (db *DB) GetAllItems() ([]*Item, error) {
	rows, err := db.conn.Query(
		"SELECT id, section_id, identifier, status, title, details_json, tags, ttl, COALESCE(created_at, CURRENT_TIMESTAMP), COALESCE(workflows, '[]') FROM items ORDER BY section_id, id",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*Item
	for rows.Next() {
		var item Item
		var createdAtStr string
		if err := rows.Scan(&item.ID, &item.SectionID, &item.Identifier, &item.Status, &item.Title, &item.DetailsJSON, &item.Tags, &item.TTL, &createdAtStr, &item.Workflows); err != nil {
			return nil, err
		}
		item.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", createdAtStr)
		items = append(items, &item)
	}
	return items, rows.Err()
}

func (db *DB) GetExpiredItems(sectionID int64) ([]*Item, error) {
	now := time.Now().Unix()
	rows, err := db.conn.Query(
		"SELECT id, section_id, identifier, status, title, details_json, tags, ttl, COALESCE(workflows, '[]') FROM items WHERE section_id = ? AND ttl > 0 AND ttl < ?",
		sectionID, now,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*Item
	for rows.Next() {
		var item Item
		if err := rows.Scan(&item.ID, &item.SectionID, &item.Identifier, &item.Status, &item.Title, &item.DetailsJSON, &item.Tags, &item.TTL, &item.Workflows); err != nil {
			return nil, err
		}
		items = append(items, &item)
	}
	return items, rows.Err()
}

func (db *DB) DeleteItem(sectionID int64, identifier string) error {
	_, err := db.conn.Exec(
		"DELETE FROM items WHERE section_id = ? AND identifier = ?",
		sectionID, identifier,
	)
	return err
}

func (db *DB) GetItemCount() (int, error) {
	var count int
	err := db.conn.QueryRow("SELECT COUNT(*) FROM items").Scan(&count)
	return count, err
}

// encodeTags is how an item's tags are stored: a JSON array, or "" for none.
func encodeTags(tags []string) (string, error) {
	if len(tags) == 0 {
		return "", nil
	}
	tagsBytes, err := json.Marshal(tags)
	if err != nil {
		return "", err
	}
	return string(tagsBytes), nil
}

// HasItem reports whether any section lists the item. Identifiers are matched
// without regard to case, since GitHub doesn't treat owner and repo names as
// case-sensitive either.
func (db *DB) HasItem(identifier string) (bool, error) {
	var count int
	err := db.conn.QueryRow(
		"SELECT COUNT(*) FROM items WHERE identifier = ? COLLATE NOCASE",
		identifier,
	).Scan(&count)
	return count > 0, err
}

// UpdateItemSummary rewrites the status, title and tags of every row listing
// the item, in whichever sections it is in, leaving its details and workflow
// ownership alone. It returns how many rows it changed.
func (db *DB) UpdateItemSummary(identifier, status, title string, tags []string) (int64, error) {
	tagsStr, err := encodeTags(tags)
	if err != nil {
		return 0, err
	}
	result, err := db.conn.Exec(
		"UPDATE items SET status = ?, title = ?, tags = ? WHERE identifier = ? COLLATE NOCASE",
		status, title, tagsStr, identifier,
	)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (db *DB) DeleteItemByIdentifier(identifier string) error {
	_, err := db.conn.Exec(
		"DELETE FROM items WHERE identifier = ?",
		identifier,
	)
	return err
}

func (db *DB) DeleteItemsNotInList(sectionID int64, identifiers []string) error {
	if len(identifiers) == 0 {
		// Delete all items in section
		_, err := db.conn.Exec("DELETE FROM items WHERE section_id = ?", sectionID)
		return err
	}

	// Build placeholders for IN clause
	placeholders := ""
	args := []interface{}{sectionID}
	for i, id := range identifiers {
		if i > 0 {
			placeholders += ","
		}
		placeholders += "?"
		args = append(args, id)
	}

	query := "DELETE FROM items WHERE section_id = ? AND identifier NOT IN (" + placeholders + ")"
	_, err := db.conn.Exec(query, args...)
	return err
}

// InsertLocalComment stores a comment on a row of the PR's diff as it is
// cached now.
func (db *DB) InsertLocalComment(owner, repo string, number int, filename string, position int64, body *string, replyToID *int64) (LocalComment, error) {
	headSHA, _, err := db.GetPullRequestSHAs(number, repo)
	if err != nil {
		slog.Warn("Error reading the head a local comment is on", "repo", repo, "pr", number, "error", err)
	}
	return db.InsertLocalCommentAt(owner, repo, number, filename, position, body, replyToID, headSHA)
}

// InsertLocalCommentAt stores a comment on a row of the PR's diff at headSHA,
// which a push may have moved the PR past since the reviewer opened it.
func (db *DB) InsertLocalCommentAt(owner, repo string, number int, filename string, position int64, body *string, replyToID *int64, headSHA string) (LocalComment, error) {
	stmt, err := db.conn.Prepare("INSERT INTO LocalComment (owner, repo, number, filename, position, body, reply_to_id, head_sha) VALUES (?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		slog.Error("Failed to prepare statement", "error", err)
		return LocalComment{}, err
	}
	defer stmt.Close()

	// Execute the insertion
	res, err := stmt.Exec(owner, repo, number, filename, position, body, replyToID, headSHA)
	if err != nil {
		slog.Error("Failed to execute insertion", "error", err)
		return LocalComment{}, err
	}

	// Get the last inserted ID
	id, err := res.LastInsertId()
	if err != nil {
		slog.Error("Failed to get last insert ID", "error", err)
		return LocalComment{}, err
	}
	return LocalComment{
		ID: id, Owner: owner, Repo: repo, Number: number, Filename: filename, Position: position, Body: body, ReplyToID: replyToID, HeadSHA: headSHA,
	}, nil
}

func (db *DB) InsertFeedback(owner, repo string, number int, body *string) error {
	stmt, err := db.conn.Prepare(
		`INSERT INTO Feedback (owner, repo, number, body) VALUES (?, ?, ?, ?)
		 ON CONFLICT(owner, repo, number) DO UPDATE SET
			body = excluded.body`,
	)
	if err != nil {
		slog.Error("Failed to prepare feedback statement", "error", err)
		return err
	}
	defer stmt.Close()

	_, err = stmt.Exec(owner, repo, number, body)
	if err != nil {
		slog.Error("Failed to execute feedback insertion", "error", err)
		return err
	}
	return nil
}

func (db *DB) GetFeedback(owner, repo string, number int) (string, error) {
	var body string
	err := db.conn.QueryRow(
		`SELECT body FROM Feedback WHERE owner = ? AND repo = ? AND number = ?`,
		owner, repo, number,
	).Scan(&body)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return body, nil
}

// Feedback is the review summary a reviewer saved for a PR (SetFeedback).
type Feedback struct {
	Owner  string
	Repo   string
	Number int
	Body   string
}

// GetAllFeedback returns every saved review summary that says something.
func (db *DB) GetAllFeedback() ([]Feedback, error) {
	rows, err := db.conn.Query("SELECT owner, repo, number, body FROM Feedback WHERE COALESCE(body, '') != ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var all []Feedback
	for rows.Next() {
		var f Feedback
		if err := rows.Scan(&f.Owner, &f.Repo, &f.Number, &f.Body); err != nil {
			return nil, err
		}
		all = append(all, f)
	}
	return all, rows.Err()
}

func (db *DB) GetAllLocalComments() ([]LocalComment, error) {
	rows, err := db.conn.Query("SELECT id, owner, repo, number, filename, position, body, reply_to_id, head_sha FROM LocalComment")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var comments []LocalComment
	for rows.Next() {
		var comment LocalComment
		if err := rows.Scan(&comment.ID, &comment.Owner, &comment.Repo, &comment.Number, &comment.Filename, &comment.Position, &comment.Body, &comment.ReplyToID, &comment.HeadSHA); err != nil {
			return nil, err
		}
		comments = append(comments, comment)
	}
	return comments, rows.Err()
}

func (db *DB) GetLocalCommentsForPR(owner, repo string, number int) ([]LocalComment, error) {
	rows, err := db.conn.Query("SELECT id, owner, repo, number, filename, position, body, reply_to_id, head_sha FROM LocalComment WHERE owner = ? AND repo = ? AND number = ?", owner, repo, number)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var comments []LocalComment
	for rows.Next() {
		var comment LocalComment
		if err := rows.Scan(&comment.ID, &comment.Owner, &comment.Repo, &comment.Number, &comment.Filename, &comment.Position, &comment.Body, &comment.ReplyToID, &comment.HeadSHA); err != nil {
			return nil, err
		}
		comments = append(comments, comment)
	}
	return comments, rows.Err()
}

func (db *DB) DeleteAllLocalComments() error {
	_, err := db.conn.Exec("DELETE FROM LocalComment")
	return err
}

func (db *DB) DeleteLocalCommentsForPR(owner, repo string, number int) error {
	_, err := db.conn.Exec("DELETE FROM LocalComment WHERE owner = ? AND repo = ? AND number = ?", owner, repo, number)
	return err
}

func (db *DB) UpdateLocalComment(id int64, body string) error {
	_, err := db.conn.Exec("UPDATE LocalComment SET body = ? WHERE id = ?", body, id)
	return err
}

func (db *DB) DeleteLocalComment(id int64) error {
	_, err := db.conn.Exec("DELETE FROM LocalComment WHERE id = ?", id)
	return err
}

func (db *DB) GetPullRequest(prNumber int, repo string) (string, string, error) {
	var body string
	var sha string
	// A PR accumulates one row per head SHA it has ever had (the UNIQUE key
	// includes latest_sha). Order by rowid DESC so we return the most recently
	// written row — i.e. the current head SHA — rather than an arbitrary (often
	// stale) one. Without this, a bare LIMIT 1 could hand back an old SHA's diff
	// or an empty placeholder row.
	err := db.conn.QueryRow(
		"SELECT body, latest_sha FROM PullRequests WHERE pr_number = ? AND repo = ? ORDER BY rowid DESC LIMIT 1",
		prNumber, repo,
	).Scan(&body, &sha)

	if err == sql.ErrNoRows {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	return body, sha, nil
}

// GetPullRequestDiffAt returns the diff cached for a PR at one of the heads it
// has had, or "" when none is.
func (db *DB) GetPullRequestDiffAt(prNumber int, repo, sha string) (string, error) {
	var body string
	err := db.conn.QueryRow(
		"SELECT body FROM PullRequests WHERE pr_number = ? AND repo = ? AND latest_sha = ?",
		prNumber, repo, sha,
	).Scan(&body)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return body, err
}

// FindPRNumbersBySHA returns the PRs in repo that have ever had sha as their
// head, by the rows cached for them. It is how a commit status, which names a
// commit but no PR, is traced back to the PRs it reports on.
func (db *DB) FindPRNumbersBySHA(repo, sha string) ([]int, error) {
	rows, err := db.conn.Query(
		"SELECT DISTINCT pr_number FROM PullRequests WHERE repo = ? AND latest_sha = ? ORDER BY pr_number",
		repo, sha,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var numbers []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		numbers = append(numbers, n)
	}
	return numbers, rows.Err()
}

// GetPullRequestSHAs returns both the head and base SHAs for a cached PR.
func (db *DB) GetPullRequestSHAs(prNumber int, repo string) (headSHA, baseSHA string, err error) {
	err = db.conn.QueryRow(
		"SELECT latest_sha, COALESCE(base_sha, '') FROM PullRequests WHERE pr_number = ? AND repo = ? ORDER BY rowid DESC LIMIT 1",
		prNumber, repo,
	).Scan(&headSHA, &baseSHA)

	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return
}

func (db *DB) UpsertPullRequest(prNumber int, repo, latestSha, baseSha, body string) error {
	// Never overwrite a cached diff with an empty body. The workflow writes a
	// SHA-only placeholder row (empty body) for PRs whose section doesn't need
	// the diff, purely so CI/SHA lookups work. Clobbering the real diff with ""
	// here would silently poison the cache and force a miss on the next review
	// open, so keep the existing body when the incoming one is empty.
	_, err := db.conn.Exec(
		`INSERT INTO PullRequests (pr_number, repo, latest_sha, base_sha, body)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(pr_number, repo, latest_sha) DO UPDATE SET
			body = CASE WHEN excluded.body != '' THEN excluded.body ELSE body END,
			base_sha = excluded.base_sha`,
		prNumber, repo, latestSha, baseSha, body,
	)
	return err
}

func (db *DB) GetPRComments(prNumber int, repo string) (string, error) {
	var commentsJSON string
	err := db.conn.QueryRow(
		"SELECT comments_json FROM PRComments WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&commentsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return commentsJSON, nil
}

func (db *DB) UpsertPRComments(prNumber int, repo, commentsJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRComments (pr_number, repo, comments_json)
		 VALUES (?, ?, ?)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			comments_json = excluded.comments_json`,
		prNumber, repo, commentsJSON,
	)
	return err
}

func (db *DB) DeletePRComments(prNumber int, repo string) error {
	_, err := db.conn.Exec(
		"DELETE FROM PRComments WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	)
	return err
}

// GetPRCommentCountsByAuthor counts the comments in a PR's cached PRComments
// entry, keyed by author login ("" for a comment without one). The entry holds
// the review comments and the conversation comments together, so the counts
// add up to the total GitHub's pull request list shows beside a PR. SQLite does
// the counting, so totalling every PR on the review list never decodes their
// comment JSON in Go. A PR with no cached comments returns an empty map.
func (db *DB) GetPRCommentCountsByAuthor(prNumber int, repo string) (map[string]int, error) {
	rows, err := db.conn.Query(
		`SELECT COALESCE(json_extract(c.value, '$.user.login'), ''), COUNT(*)
		 FROM PRComments p, json_each(p.comments_json) c
		 WHERE p.pr_number = ? AND p.repo = ? AND c.type = 'object'
		 GROUP BY 1`,
		prNumber, repo,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var login string
		var count int
		if err := rows.Scan(&login, &count); err != nil {
			return nil, err
		}
		counts[login] = count
	}
	return counts, rows.Err()
}

func (db *DB) DeletePullRequests(prNumber int, repo string) error {
	_, err := db.conn.Exec(
		"DELETE FROM PullRequests WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	)
	return err
}

func (db *DB) GetRequestedReviewers(prNumber int, repo string) (string, error) {
	var reviewersJSON string
	err := db.conn.QueryRow(
		"SELECT reviewers_json FROM RequestedReviewers WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&reviewersJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return reviewersJSON, nil
}

func (db *DB) UpsertRequestedReviewers(prNumber int, repo, reviewersJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO RequestedReviewers (pr_number, repo, reviewers_json)
		 VALUES (?, ?, ?)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			reviewers_json = excluded.reviewers_json`,
		prNumber, repo, reviewersJSON,
	)
	return err
}

func (db *DB) GetCIStatus(prNumber int, repo string, sha string) (string, error) {
	var statusJSON string
	err := db.conn.QueryRow(
		"SELECT status_json FROM CIStatus WHERE pr_number = ? AND repo = ? AND sha = ?",
		prNumber, repo, sha,
	).Scan(&statusJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return statusJSON, nil
}

func (db *DB) UpsertCIStatus(prNumber int, repo, sha, statusJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO CIStatus (pr_number, repo, sha, status_json)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(pr_number, repo, sha) DO UPDATE SET
			status_json = excluded.status_json`,
		prNumber, repo, sha, statusJSON,
	)
	return err
}

func (db *DB) GetPRMetadataCache(owner string, repo string, prNumber int) (string, error) {
	var metadataJSON string
	err := db.conn.QueryRow(
		"SELECT metadata_json FROM PRMetadataCache WHERE owner = ? AND repo = ? AND pr_number = ?",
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

func (db *DB) UpsertPRMetadataCache(owner string, repo string, prNumber int, metadataJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRMetadataCache (owner, repo, pr_number, metadata_json, cached_at)
		 VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(pr_number, repo, owner) DO UPDATE SET
			metadata_json = excluded.metadata_json,
			cached_at = CURRENT_TIMESTAMP`,
		owner, repo, prNumber, metadataJSON,
	)
	return err
}

func (db *DB) GetReleaseStatus(owner string, repo string, prNumber int) (string, error) {
	var status string
	err := db.conn.QueryRow(
		"SELECT release_status FROM PRMetadataCache WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&status)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return status, nil
}

func (db *DB) UpsertReleaseStatus(owner string, repo string, prNumber int, releaseStatus string) error {
	_, err := db.conn.Exec(
		`UPDATE PRMetadataCache SET release_status = ? WHERE owner = ? AND repo = ? AND pr_number = ?`,
		releaseStatus, owner, repo, prNumber,
	)
	return err
}

func (db *DB) DeletePRMetadataCache(owner string, repo string, prNumber int) error {
	_, err := db.conn.Exec(
		"DELETE FROM PRMetadataCache WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	return err
}

// GetItemWorkflowInfo returns the time the item was first added by the workflow and its section name.
// The identifier should be in the format "{repo}-{prNumber}" (e.g. "chaturbate-1234").
func (db *DB) GetItemWorkflowInfo(identifier string) (time.Time, string, error) {
	var createdAtStr string
	var sectionName string
	err := db.conn.QueryRow(
		`SELECT i.created_at, s.section_name
		 FROM items i
		 JOIN sections s ON i.section_id = s.id
		 WHERE i.identifier = ?
		 LIMIT 1`,
		identifier,
	).Scan(&createdAtStr, &sectionName)
	if err == sql.ErrNoRows {
		return time.Time{}, "", nil
	}
	if err != nil {
		return time.Time{}, "", err
	}
	// SQLite stores CURRENT_TIMESTAMP as "YYYY-MM-DD HH:MM:SS"
	t, err := time.Parse("2006-01-02 15:04:05", createdAtStr)
	if err != nil {
		// Try RFC3339 fallback
		t, err = time.Parse(time.RFC3339, createdAtStr)
		if err != nil {
			return time.Time{}, sectionName, nil
		}
	}
	return t, sectionName, nil
}

func (item *Item) GetDetails() ([]string, error) {
	var details []string
	if err := json.Unmarshal([]byte(item.DetailsJSON), &details); err != nil {
		return nil, err
	}
	return details, nil
}

// GetWorkflows returns the list of workflow names that maintain this item.
func (item *Item) GetWorkflows() []string {
	return decodeWorkflowList(item.Workflows)
}

func (item *Item) GetTags() ([]string, error) {
	if item.Tags == "" {
		return []string{}, nil
	}
	var tags []string
	if err := json.Unmarshal([]byte(item.Tags), &tags); err != nil {
		// Fallback: treat as comma-separated
		return []string{}, nil
	}
	return tags, nil
}

// Transaction support
func (db *DB) Begin() (*sql.Tx, error) {
	return db.conn.Begin()
}

func (db *DB) GetPRReviews(prNumber int, repo string) (string, error) {
	var reviewsJSON string
	err := db.conn.QueryRow(
		"SELECT reviews_json FROM PRReviews WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&reviewsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return reviewsJSON, nil
}

func (db *DB) UpsertPRReviews(prNumber int, repo, reviewsJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRReviews (pr_number, repo, reviews_json)
		 VALUES (?, ?, ?)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			reviews_json = excluded.reviews_json`,
		prNumber, repo, reviewsJSON,
	)
	return err
}

func (db *DB) DeletePRReviews(prNumber int, repo string) error {
	_, err := db.conn.Exec(
		"DELETE FROM PRReviews WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	)
	return err
}

func (db *DB) GetPRCommits(prNumber int, repo string) (string, error) {
	var commitsJSON string
	err := db.conn.QueryRow(
		"SELECT commits_json FROM PRCommits WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&commitsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return commitsJSON, nil
}

func (db *DB) UpsertPRCommits(prNumber int, repo, commitsJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRCommits (pr_number, repo, commits_json)
		 VALUES (?, ?, ?)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			commits_json = excluded.commits_json`,
		prNumber, repo, commitsJSON,
	)
	return err
}

func (db *DB) DeletePRCommits(prNumber int, repo string) error {
	_, err := db.conn.Exec(
		"DELETE FROM PRCommits WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	)
	return err
}

// Review-thread resolution state comes from GitHub's GraphQL API (the REST API
// does not expose it), so it gets its own cache alongside the other PR caches.

func (db *DB) GetPRReviewThreads(prNumber int, repo string) (string, error) {
	var threadsJSON string
	err := db.conn.QueryRow(
		"SELECT threads_json FROM PRReviewThreads WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&threadsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return threadsJSON, nil
}

func (db *DB) UpsertPRReviewThreads(prNumber int, repo, threadsJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRReviewThreads (pr_number, repo, threads_json)
		 VALUES (?, ?, ?)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			threads_json = excluded.threads_json`,
		prNumber, repo, threadsJSON,
	)
	return err
}

func (db *DB) DeletePRReviewThreads(prNumber int, repo string) error {
	_, err := db.conn.Exec(
		"DELETE FROM PRReviewThreads WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	)
	return err
}

// Who reacted to a comment is a fetch of its own (the comment lists report
// per-emoji totals but not the logins behind them), so reactions get their own
// cache rather than being folded into the comment and review rows. Keeping them separate lets a
// thumbs-up refresh without rewriting a comment cache whose contents have not
// changed.

func (db *DB) GetPRReactions(prNumber int, repo string) (string, error) {
	var reactionsJSON string
	err := db.conn.QueryRow(
		"SELECT reactions_json FROM PRReactions WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&reactionsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return reactionsJSON, nil
}

func (db *DB) UpsertPRReactions(prNumber int, repo, reactionsJSON string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRReactions (pr_number, repo, reactions_json)
		 VALUES (?, ?, ?)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			reactions_json = excluded.reactions_json`,
		prNumber, repo, reactionsJSON,
	)
	return err
}

func (db *DB) DeletePRReactions(prNumber int, repo string) error {
	_, err := db.conn.Exec(
		"DELETE FROM PRReactions WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	)
	return err
}

// GetPRTeamReviews returns the cached required-team review statuses for a PR as
// JSON. An empty string means no row: the difference between "this PR has never
// had its teams resolved" and "this PR has no required teams" (which caches as
// "[]") is what stops the workflow re-asking GitHub for the request history on
// every cycle.
func (db *DB) GetPRTeamReviews(prNumber int, repo string) (string, error) {
	var teamsJSON string
	err := db.conn.QueryRow(
		"SELECT teams_json FROM PRTeamReviews WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&teamsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return teamsJSON, nil
}

// GetPRTeamReviewsAsOf returns the updated_at the forge gave the PR when the
// reviews behind its cached required-team statuses were fetched, so a PR that
// still has it has had no review since. Empty when that isn't known.
func (db *DB) GetPRTeamReviewsAsOf(prNumber int, repo string) (string, error) {
	var prUpdatedAt string
	err := db.conn.QueryRow(
		"SELECT pr_updated_at FROM PRTeamReviews WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&prUpdatedAt)

	if err == sql.ErrNoRows {
		return "", nil
	}
	return prUpdatedAt, err
}

// UpsertPRTeamReviews caches a PR's required-team review statuses. prUpdatedAt
// is what GetPRTeamReviewsAsOf returns for them; empty for statuses worked out
// from anything but reviews fetched just now.
func (db *DB) UpsertPRTeamReviews(prNumber int, repo, teamsJSON, prUpdatedAt string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRTeamReviews (pr_number, repo, teams_json, pr_updated_at, updated_at)
		 VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			teams_json = excluded.teams_json,
			pr_updated_at = excluded.pr_updated_at,
			updated_at = CURRENT_TIMESTAMP`,
		prNumber, repo, teamsJSON, prUpdatedAt,
	)
	return err
}

func (db *DB) DeletePRTeamReviews(prNumber int, repo string) error {
	_, err := db.conn.Exec(
		"DELETE FROM PRTeamReviews WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	)
	return err
}

// Whether a PR merges into its base without conflicts is GitHub's answer for
// one particular head commit, and GitHub works it out afresh — answering
// "unknown" in the meantime — after every push to the PR and every move of its
// base branch.

// RecordPRMergeability stores what GitHub just said about whether a PR merges
// cleanly — one of git_tools' Mergeability* states — for headSHA.
//
// "unknown" for the head already on record keeps the answer recorded for it:
// GitHub is only rechecking after the base branch moved, and its last answer
// for this code is still the best there is, so the review list doesn't lose a
// conflict every time someone merges elsewhere. "unknown" for a new head
// replaces it, because the old answer was about other code.
func (db *DB) RecordPRMergeability(prNumber int, repo, headSHA, state string) error {
	_, err := db.conn.Exec(
		`INSERT INTO PRMergeability (pr_number, repo, head_sha, state)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(pr_number, repo) DO UPDATE SET
			state = CASE
				WHEN excluded.state = 'unknown' AND excluded.head_sha = PRMergeability.head_sha
				THEN PRMergeability.state
				ELSE excluded.state
			END,
			head_sha = excluded.head_sha`,
		prNumber, repo, headSHA, state,
	)
	return err
}

// GetPRMergeability returns the mergeability recorded for a PR and the head SHA
// it was recorded for, or two empty strings when none has been.
func (db *DB) GetPRMergeability(prNumber int, repo string) (state, headSHA string, err error) {
	err = db.conn.QueryRow(
		"SELECT state, head_sha FROM PRMergeability WHERE pr_number = ? AND repo = ?",
		prNumber, repo,
	).Scan(&state, &headSHA)
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return state, headSHA, err
}

func (db *DB) Exec(query string, args ...interface{}) (sql.Result, error) {
	return db.conn.Exec(query, args...)
}

func (db *DB) Query(query string, args ...interface{}) (*sql.Rows, error) {
	return db.conn.Query(query, args...)
}

func (db *DB) QueryRow(query string, args ...interface{}) *sql.Row {
	return db.conn.QueryRow(query, args...)
}

// LogAPICallStats persists per-type GitHub API call counts and post-cycle rate limit
// status for a completed workflow cycle, with nothing known about its traffic
// (see InsertAPICallStats).
func (db *DB) LogAPICallStats(prList, prSpecific, comments, issueComments, ciStatus, diff, reviews, combinedStatus, checkRuns, commits, reviewThreads, teamReviews, reactions int64, rateLimitRemaining, rateLimitLimit int, rateLimitResetAt string) error {
	return db.InsertAPICallStats(APICallStatsRow{
		PRList: prList, PRSpecific: prSpecific, Comments: comments, IssueComments: issueComments,
		CIStatus: ciStatus, Diff: diff, Reviews: reviews, CombinedStatus: combinedStatus,
		CheckRuns: checkRuns, Commits: commits, ReviewThreads: reviewThreads,
		TeamReviews: teamReviews, Reactions: reactions,
		RateLimitRemaining: rateLimitRemaining, RateLimitLimit: rateLimitLimit, RateLimitResetAt: rateLimitResetAt,
		Requests: -1, NotModified: -1, SearchRequests: -1, GraphQLRequests: -1,
		GraphQLRemaining: -1, GraphQLLimit: -1,
	})
}

// InsertAPICallStats records a completed cycle. Total is worked out from the
// per-type counts; ID and RecordedAt are the database's to fill in.
func (db *DB) InsertAPICallStats(r APICallStatsRow) error {
	total := r.PRList + r.PRSpecific + r.Comments + r.IssueComments + r.CIStatus + r.Diff + r.Reviews +
		r.CombinedStatus + r.CheckRuns + r.Commits + r.ReviewThreads + r.TeamReviews + r.Reactions
	_, err := db.conn.Exec(
		`INSERT INTO APICallStats
			(pr_list, pr_specific, comments, issue_comments, ci_status, diff, reviews, combined_status, check_runs, commits, review_threads, team_reviews, reactions, total,
			 rate_limit_remaining, rate_limit_limit, rate_limit_reset_at,
			 mode, requests, not_modified, search_requests, graphql_requests, webhook_deliveries, webhook_api_calls, graphql_remaining, graphql_limit)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.PRList, r.PRSpecific, r.Comments, r.IssueComments, r.CIStatus, r.Diff, r.Reviews, r.CombinedStatus,
		r.CheckRuns, r.Commits, r.ReviewThreads, r.TeamReviews, r.Reactions, total,
		r.RateLimitRemaining, r.RateLimitLimit, r.RateLimitResetAt,
		r.Mode, r.Requests, r.NotModified, r.SearchRequests, r.GraphQLRequests, r.WebhookDeliveries, r.WebhookAPICalls,
		r.GraphQLRemaining, r.GraphQLLimit,
	)
	return err
}

// LogWorkflowCycle records a completed workflow cycle in the DB.
func (db *DB) LogWorkflowCycle() error {
	_, err := db.conn.Exec("INSERT INTO WorkflowCycleLog (completed_at) VALUES (CURRENT_TIMESTAMP)")
	return err
}

// GetLastWorkflowCycleTime returns the time of the most recently completed cycle,
// or the zero time if no cycle has been logged.
func (db *DB) GetLastWorkflowCycleTime() (time.Time, error) {
	var completedAtStr string
	err := db.conn.QueryRow(
		"SELECT completed_at FROM WorkflowCycleLog ORDER BY id DESC LIMIT 1",
	).Scan(&completedAtStr)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	t, parseErr := time.Parse("2006-01-02 15:04:05", completedAtStr)
	if parseErr != nil {
		t, parseErr = time.Parse(time.RFC3339, completedAtStr)
		if parseErr != nil {
			return time.Time{}, parseErr
		}
	}
	return t, nil
}
