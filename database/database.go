package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// ErrNotFound is returned by the methods that act on one row on someone's
// behalf — editing a draft comment, touching a user — when no row matches.
// For the per-user rows that includes a row that exists but belongs to another
// user: the caller learns nothing about rows that aren't theirs.
var ErrNotFound = errors.New("not found")

// Section is one heading of a dashboard. UserLogin is the user whose dashboard
// it belongs to; "" is the server's own, which is what local mode and the
// workflows in the server's config file write to.
type Section struct {
	ID          int64
	UserLogin   string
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
	UserLogin string // the user drafting it; "" for the server's own identity
	Owner     string // GitHub owner/org
	Repo      string // GitHub repository name
	Number    int    // PR number
	Filename  string // going to be the rel file like src/main.rs
	Position  int64
	Body      *string
	ReplyToID *int64 // ID of the comment being replied to, or nil if top-level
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

// sectionsColumns is the shape of the sections table, shared by the schema a
// fresh database is created with and the rebuild that migrates an older one,
// so the two cannot drift apart. Section names are unique per user rather than
// across the database: two users may both have a "Needs Review".
const sectionsColumns = `
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_login TEXT NOT NULL DEFAULT '',
		section_name TEXT NOT NULL,
		priority INTEGER DEFAULT 0,
		UNIQUE(user_login, section_name)`

// feedbackColumns is the shape of the Feedback table, shared the same way.
// Each user keeps their own feedback on a PR.
const feedbackColumns = `
		id INTEGER PRIMARY KEY,
		user_login TEXT NOT NULL DEFAULT '',
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		number INTEGER NOT NULL,
		body TEXT,
		UNIQUE(user_login, owner, repo, number)`

// prCacheTable is one of the caches of what GitHub says about a PR — its diff,
// comments, reviews, CI and the rest — and the shape it is created with.
type prCacheTable struct {
	name string
	// columns is the table's definition, shared by the schema a fresh
	// database is created with and the rebuild that migrates an older one.
	columns string
	// data lists its columns besides owner, repo and pr_number, which the
	// migration copies across.
	data string
}

// prCacheTables are keyed by the PR's owner as well as its repository's name
// and number. They used to be keyed by the short name alone, which two
// owners' repositories can share — orgA/api and orgB/api — and which on a
// hosted server any user can make the server fetch for a repository of their
// own (a fork of the same name, one PR in it, a SyncPR): its diff, head and
// comments were then served for the other owner's PR of the same number.
// Both names are kept lower-cased (foldOwnerRepo).
var prCacheTables = []prCacheTable{
	{"PullRequests", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		latest_sha TEXT NOT NULL,
		base_sha TEXT NOT NULL DEFAULT '',
		body TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number, latest_sha)`, "latest_sha, base_sha, body"},
	{"PRComments", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		comments_json TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number)`, "comments_json"},
	{"RequestedReviewers", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		reviewers_json TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number)`, "reviewers_json"},
	{"PRReviews", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		reviews_json TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number)`, "reviews_json"},
	{"PRCommits", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		commits_json TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number)`, "commits_json"},
	{"PRReviewThreads", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		threads_json TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number)`, "threads_json"},
	{"PRReactions", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		reactions_json TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number)`, "reactions_json"},
	{"PRTeamReviews", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		teams_json TEXT NOT NULL,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(owner, repo, pr_number)`, "teams_json, updated_at"},
	// Whether each PR merges cleanly, as GitHub last answered for head_sha
	// (see RecordPRMergeability).
	{"PRMergeability", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		head_sha TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL DEFAULT '',
		UNIQUE(owner, repo, pr_number)`, "head_sha, state"},
	{"CIStatus", `
		owner TEXT NOT NULL,
		repo TEXT NOT NULL,
		pr_number INTEGER NOT NULL,
		sha TEXT NOT NULL,
		status_json TEXT NOT NULL,
		UNIQUE(owner, repo, pr_number, sha)`, "sha, status_json"},
}

// foldOwnerRepo is how a PR's owner and repository are spelled in the keys of
// the tables that hold what is known about a PR — the PR caches, the PR
// metadata, plugin and AI feature results, its worktree and the workflow
// action log: lower-cased. GitHub treats both names without regard to case, and they
// reach these tables in more than one spelling. A workflow cycle keys a PR by
// its repository as the config spells it ("acme/widgets"); a webhook delivery
// by GitHub's own spelling ("Acme/widgets"), as do clients, which take it from
// the PR; the browser extension by whatever the page's URL says. Every
// accessor folds the key on the way in and out, so each spelling reads and
// writes the same rows: a delivery patches the caches a cycle wrote, and a
// client reads them.
func foldOwnerRepo(owner, repo string) (string, string) {
	return strings.ToLower(owner), strings.ToLower(repo)
}

// prCacheOwner is the owner a short-name cache row is migrated under: the one
// owner the database knows a PR of that repository name and number under —
// from the caches that were always keyed by owner — or "" when it knows none,
// or more than one, and cannot tell whose the row is. Owners and repositories
// that differ only in case are one (foldOwnerRepo).
const prCacheOwner = `COALESCE((
	SELECT CASE WHEN COUNT(DISTINCT lower(k.owner)) = 1 THEN lower(MIN(k.owner)) END FROM (
		SELECT owner, repo, pr_number FROM PRMetadataCache
		UNION SELECT owner, repo, pr_number FROM PluginResults
		UNION SELECT owner, repo, pr_number FROM AIResults
		UNION SELECT owner, repo, pr_number FROM Worktrees
	) k WHERE lower(k.repo) = lower(%[1]s.repo) AND k.pr_number = %[1]s.pr_number AND k.owner != ''
), '')`

// migratePRCacheOwners rebuilds each PR cache that predates its owner column,
// filing every row under its PR's owner where the database can tell it
// (prCacheOwner) and dropping the rest: a cache row nobody can vouch for is
// fetched again rather than served for the wrong PR. Each table checks for the
// column first, so running this against a migrated database does nothing.
func (db *DB) migratePRCacheOwners() error {
	for _, t := range prCacheTables {
		migrated, err := db.hasColumn(t.name, "owner")
		if err != nil {
			return err
		}
		if migrated {
			continue
		}
		data := t.data
		if t.name == "PullRequests" {
			data = "latest_sha, COALESCE(base_sha, ''), body"
		}
		if err := db.rebuildTable(t.name, t.columns,
			"owner, repo, pr_number, "+t.data,
			fmt.Sprintf(prCacheOwner, t.name)+", repo, pr_number, "+data); err != nil {
			return fmt.Errorf("rebuilding %s: %w", t.name, err)
		}
		res, err := db.conn.Exec("DELETE FROM " + t.name + " WHERE owner = ''")
		if err != nil {
			return err
		}
		dropped, _ := res.RowsAffected()
		slog.Info("Migrated a PR cache to keys with the PR's owner", "table", t.name, "dropped_rows_of_unknown_owner", dropped)
	}
	return nil
}

// foldedTable is a table whose keys foldOwnerRepo spells, and how
// foldPRKeyCase chooses between rows that turn out to be one PR's once their
// keys are folded.
type foldedTable struct {
	name string
	// key lists the columns that identify a row together with its owner and
	// repository — the rest of its UNIQUE constraint. Empty for a table
	// without one, whose rows are only re-spelled.
	key string
	// newest orders the rows of one key best first: the most recently
	// written as far as the table can tell (its timestamp where it keeps one,
	// otherwise the row inserted last), and for a diff one that holds it over
	// a SHA-only placeholder. The first is kept.
	newest string
}

var foldedTables = []foldedTable{
	{"PullRequests", "pr_number, latest_sha", "(body != '') DESC, rowid DESC"},
	{"PRComments", "pr_number", "rowid DESC"},
	{"RequestedReviewers", "pr_number", "rowid DESC"},
	{"PRReviews", "pr_number", "rowid DESC"},
	{"PRCommits", "pr_number", "rowid DESC"},
	{"PRReviewThreads", "pr_number", "rowid DESC"},
	{"PRReactions", "pr_number", "rowid DESC"},
	{"PRTeamReviews", "pr_number", "updated_at DESC, rowid DESC"},
	{"PRMergeability", "pr_number", "rowid DESC"},
	{"CIStatus", "pr_number, sha", "rowid DESC"},
	{"PRMetadataCache", "pr_number", "cached_at DESC, rowid DESC"},
	{"PluginResults", "pr_number, plugin_name", "updated_at DESC, rowid DESC"},
	{"AIResults", "pr_number, feature_name", "updated_at DESC, rowid DESC"},
	{"Worktrees", "pr_number", "created_at DESC, rowid DESC"},
	{"WorkflowActionLog", "", ""},
}

// foldPRKeyCase brings the keys an older database wrote into the spelling
// foldOwnerRepo gives them. Rows whose owner or repository differ only in case
// are one PR's — a cycle wrote one under the config's spelling, a client or a
// webhook delivery the other under GitHub's — so of each such set the best is
// kept (foldedTable.newest) and the rest are dropped. Which one survives
// matters for a cycle at most: the first after the upgrade refreshes every PR
// a workflow lists (with webhooks on, the first cycle is always a full
// refresh), rewriting its caches. Rows keep their rowids, so the most recent
// head of a PR is still the PullRequests row written last. A table whose keys
// are all folded already is left alone, so running this against a migrated
// database changes nothing.
func (db *DB) foldPRKeyCase() error {
	for _, t := range foldedTables {
		var unfolded bool
		if err := db.conn.QueryRow(
			"SELECT EXISTS (SELECT 1 FROM " + t.name + " WHERE owner != lower(owner) OR repo != lower(repo))",
		).Scan(&unfolded); err != nil {
			return fmt.Errorf("reading %s: %w", t.name, err)
		}
		if !unfolded {
			continue
		}
		if err := db.foldTableKeys(t); err != nil {
			return fmt.Errorf("folding %s: %w", t.name, err)
		}
	}
	return nil
}

// foldTableKeys is foldPRKeyCase for one table, in one transaction: drop the
// rows another spelling of their key outranks, then re-spell the rest. Once
// the duplicates are gone the re-spelling cannot collide with a UNIQUE
// constraint.
func (db *DB) foldTableKeys(t foldedTable) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var dropped int64
	if t.key != "" {
		res, err := tx.Exec(`DELETE FROM ` + t.name + ` WHERE rowid IN (
			SELECT rowid FROM (
				SELECT rowid, ROW_NUMBER() OVER (
					PARTITION BY lower(owner), lower(repo), ` + t.key + `
					ORDER BY ` + t.newest + `
				) AS rank FROM ` + t.name + `
			) WHERE rank > 1
		)`)
		if err != nil {
			return err
		}
		dropped, _ = res.RowsAffected()
	}
	res, err := tx.Exec("UPDATE " + t.name + " SET owner = lower(owner), repo = lower(repo) WHERE owner != lower(owner) OR repo != lower(repo)")
	if err != nil {
		return err
	}
	folded, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Info("Folded the case of PR keys", "table", t.name, "rows_respelled", folded, "case_variants_dropped", dropped)
	return nil
}

func (db *DB) initSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS sections (` + sectionsColumns + `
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
			user_login TEXT NOT NULL DEFAULT ''
		);

	CREATE TABLE IF NOT EXISTS Feedback (` + feedbackColumns + `
	);

	-- The users a hosted server keeps dashboards for (see users.go). login is
	-- case-insensitive, like a GitHub login; the token itself is never stored,
	-- only its hash. The JSON columns are the user's own SectionPriority,
	-- SectionSorting and fallback Repos, the per-user counterparts of the
	-- config file's keys. github_token is the user's own GitHub credential,
	-- sealed by the server (github_credentials.go); NULL until they link one.
	CREATE TABLE IF NOT EXISTS users (
		login TEXT PRIMARY KEY COLLATE NOCASE,
		token_hash TEXT NOT NULL UNIQUE,
		section_priority TEXT NOT NULL DEFAULT '{}',
		section_sorting TEXT NOT NULL DEFAULT '{}',
		repos TEXT NOT NULL DEFAULT '[]',
		github_token TEXT,
		is_admin INTEGER NOT NULL DEFAULT 0,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		last_seen TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	-- The bearer tokens of users an administrator deleted (DeleteUser), by
	-- hash. RegisterUser refuses them, so a client still holding one — a
	-- squatter's, reconnecting — cannot claim the login again with it. The
	-- retention sweep revokes none: a user it deletes gets their token back.
	CREATE TABLE IF NOT EXISTS revoked_tokens (
		token_hash TEXT PRIMARY KEY,
		login TEXT NOT NULL,
		revoked_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	);

	-- Each user's workflows, one config.RawWorkflow as JSON per row, in the
	-- order the user listed them.
	CREATE TABLE IF NOT EXISTS user_workflows (
		user_login TEXT NOT NULL COLLATE NOCASE REFERENCES users(login) ON DELETE CASCADE,
		position INTEGER NOT NULL,
		name TEXT NOT NULL,
		workflow_json TEXT NOT NULL,
		PRIMARY KEY (user_login, name)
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
	CREATE INDEX IF NOT EXISTS idx_localcomments_pr ON LocalComment(owner, repo, number);
	CREATE INDEX IF NOT EXISTS idx_plugin_results_pr ON PluginResults(owner, repo, pr_number);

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
	`

	_, err := db.conn.Exec(schema)
	if err != nil {
		return err
	}
	// Created here rather than in the schema block so their shape has one
	// definition (prCacheTables); an older database keeps its tables until
	// migratePRCacheOwners rebuilds them.
	for _, t := range prCacheTables {
		if _, err := db.conn.Exec("CREATE TABLE IF NOT EXISTS " + t.name + " (" + t.columns + "\n\t)"); err != nil {
			return err
		}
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
	// Migration: per-user dashboards. Unlike the migrations above, a failure
	// here fails NewDB: every query on these tables names user_login, so a
	// database left without it would not work at all. Each step rolls back on
	// failure, leaving the database as the previous version wrote it.
	if err := db.migratePerUserColumns(); err != nil {
		return fmt.Errorf("migrating to per-user dashboards: %w", err)
	}
	// Likewise: every query on the PR caches names owner.
	if err := db.migratePRCacheOwners(); err != nil {
		return fmt.Errorf("migrating the PR caches to keys with the PR's owner: %w", err)
	}
	// And every accessor reads them folded, so a key left in another case
	// would never be found again.
	if err := db.foldPRKeyCase(); err != nil {
		return fmt.Errorf("folding the case of PR keys: %w", err)
	}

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

// migratePerUserColumns gives sections, Feedback and LocalComment the
// user_login column that says whose dashboard a row belongs to. Every existing
// row becomes the server's own, the empty login, which is the only identity
// there was.
//
// sections and Feedback also widen their UNIQUE constraint to include it,
// which SQLite can only do by rebuilding the table. LocalComment has no
// constraint to widen, so it just gains the column. Each step checks for the
// column first, so running this against a migrated database does nothing.
func (db *DB) migratePerUserColumns() error {
	migrated, err := db.hasColumn("sections", "user_login")
	if err != nil {
		return err
	}
	if !migrated {
		if err := db.rebuildTable("sections", sectionsColumns,
			"id, user_login, section_name, priority",
			"id, '', section_name, priority"); err != nil {
			return fmt.Errorf("rebuilding sections: %w", err)
		}
		slog.Info("Migrated sections to per-user dashboards")
	}

	migrated, err = db.hasColumn("Feedback", "user_login")
	if err != nil {
		return err
	}
	if !migrated {
		if err := db.rebuildTable("Feedback", feedbackColumns,
			"id, user_login, owner, repo, number, body",
			"id, '', owner, repo, number, body"); err != nil {
			return fmt.Errorf("rebuilding Feedback: %w", err)
		}
		slog.Info("Migrated Feedback to per-user dashboards")
	}

	migrated, err = db.hasColumn("LocalComment", "user_login")
	if err != nil {
		return err
	}
	if !migrated {
		if _, err := db.conn.Exec("ALTER TABLE LocalComment ADD COLUMN user_login TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("adding user_login to LocalComment: %w", err)
		}
	}
	// Indexed here rather than in the schema block, for the same reason as the
	// WorkflowActionLog indexes: on an unmigrated table the column doesn't
	// exist yet when the schema block runs.
	if _, err := db.conn.Exec("CREATE INDEX IF NOT EXISTS idx_localcomments_user_pr ON LocalComment(user_login, owner, repo, number)"); err != nil {
		return err
	}
	return nil
}

// hasColumn reports whether table has the named column.
func (db *DB) hasColumn(table, column string) (bool, error) {
	var count int
	err := db.conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table, column).Scan(&count)
	return count > 0, err
}

// rebuildTable gives table a new shape by SQLite's recipe for the changes
// ALTER TABLE cannot make (https://www.sqlite.org/lang_altertable.html#otheralter):
// create the new table, copy every row across, drop the old one and rename the
// new one into its place, in one transaction. columns is the new table's
// definition; insertColumns lists the new table's columns the copy fills and
// selectExprs the expressions, read from the old table, that fill them. The
// copy carries ids across, so anything that refers to a row by id still finds
// it. The rebuild does not carry over indexes of the table's own beyond its
// constraints; none of the tables rebuilt today needs one, and the old ones
// go with the old table.
//
// Foreign keys are switched off for the rebuild, on the one connection it runs
// on. With them on, dropping sections deletes every row of items through its
// ON DELETE CASCADE. The pragma is a no-op inside a transaction, so it is set
// before BEGIN and restored after COMMIT, and the connection is pinned so the
// pragma and the transaction are guaranteed to share it. foreign_key_check
// stands in for the enforcement that was off: a rebuild that leaves a
// reference dangling is rolled back.
func (db *DB) rebuildTable(table, columns, insertColumns, selectExprs string) error {
	ctx := context.Background()
	conn, err := db.conn.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	rebuildErr := rebuildTableOn(ctx, conn, table, columns, insertColumns, selectExprs)
	// Back on before the connection returns to the pool, whatever happened:
	// every other query relies on the cascade. Should this fail, NewDB fails
	// with it and closes the pool, connection included.
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
		return errors.Join(rebuildErr, fmt.Errorf("re-enabling foreign keys: %w", err))
	}
	return rebuildErr
}

// rebuildTableOn is rebuildTable's transaction, run on a connection that has
// foreign keys off.
func rebuildTableOn(ctx context.Context, conn *sql.Conn, table, columns, insertColumns, selectExprs string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Violations that predate the rebuild — rows a database written with
	// foreign keys off left dangling — are not the rebuild's doing, and
	// refusing to start over them would strand the database. Only new ones
	// fail it.
	violationsBefore, err := countForeignKeyViolations(ctx, tx)
	if err != nil {
		return err
	}
	if violationsBefore > 0 {
		slog.Warn("Database already had dangling foreign keys before the rebuild", "table", table, "violations", violationsBefore)
	}

	// AUTOINCREMENT promises an id is never reused, which it keeps by
	// remembering the highest id the table has ever had. The copy only
	// teaches the new table the highest id it holds now, so carry the old
	// mark across: otherwise a deleted section's id could come back.
	var highWater int64
	var hasSequence int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'sqlite_sequence'").Scan(&hasSequence); err != nil {
		return err
	}
	if hasSequence > 0 {
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM sqlite_sequence WHERE name = ?", table).Scan(&highWater); err != nil {
			return err
		}
	}

	newTable := table + "_rebuild"
	statements := []string{
		"CREATE TABLE " + newTable + " (" + columns + ")",
		"INSERT INTO " + newTable + " (" + insertColumns + ") SELECT " + selectExprs + " FROM " + table,
		"DROP TABLE " + table,
		"ALTER TABLE " + newTable + " RENAME TO " + table,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}

	if highWater > 0 {
		res, err := tx.ExecContext(ctx, "UPDATE sqlite_sequence SET seq = MAX(seq, ?) WHERE name = ?", highWater, table)
		if err != nil {
			return err
		}
		// No row when the copy carried no rows across.
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			if _, err := tx.ExecContext(ctx, "INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)", table, highWater); err != nil {
				return err
			}
		}
	}

	violationsAfter, err := countForeignKeyViolations(ctx, tx)
	if err != nil {
		return err
	}
	if violationsAfter > violationsBefore {
		return fmt.Errorf("rebuild left %d foreign key references dangling", violationsAfter-violationsBefore)
	}
	return tx.Commit()
}

// countForeignKeyViolations counts the rows PRAGMA foreign_key_check reports:
// one per row whose reference matches no parent row.
func countForeignKeyViolations(ctx context.Context, tx *sql.Tx) (int, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
	}
	return count, rows.Err()
}

func (db *DB) AddWorktree(prNumber int, repo, owner, path, branch string) error {
	owner, repo = foldOwnerRepo(owner, repo)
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
	owner, repo = foldOwnerRepo(owner, repo)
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
	owner, repo = foldOwnerRepo(owner, repo)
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
	owner, repo = foldOwnerRepo(owner, repo)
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
	owner, repo = foldOwnerRepo(owner, repo)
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

// GetPluginResultState retrieves the SHA a plugin's stored result is for, its
// status and the call type of the run that wrote it, all empty when there is
// none. A row written before call types were stored has an empty call type.
func (db *DB) GetPluginResultState(owner, repo string, prNumber int, pluginName string) (sha, status, callType string, err error) {
	owner, repo = foldOwnerRepo(owner, repo)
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

// DeletePluginResultsForPR clears plugin results for a PR to force rerun
// If pluginName is empty, all plugin results for the PR are deleted
func (db *DB) DeletePluginResultsForPR(owner, repo string, prNumber int, pluginName string) error {
	owner, repo = foldOwnerRepo(owner, repo)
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

// GetOrCreateSection returns user's section of that name, creating it with
// the given priority if it doesn't exist and updating its priority if that
// has changed.
func (db *DB) GetOrCreateSection(user, sectionName string, priority int) (*Section, error) {
	section, err := db.GetSection(user, sectionName)

	if err == sql.ErrNoRows {
		result, err := db.conn.Exec(
			"INSERT INTO sections (user_login, section_name, priority) VALUES (?, ?, ?)",
			user, sectionName, priority,
		)
		if err != nil {
			return nil, err
		}
		id, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}
		slog.Info("Created new section", "user", user, "section", sectionName, "id", id)
		return &Section{
			ID:          id,
			UserLogin:   user,
			SectionName: sectionName,
			Priority:    priority,
		}, nil
	} else if err != nil {
		return nil, err
	}

	// If priority changed, update it
	if section.Priority != priority {
		_, err := db.conn.Exec("UPDATE sections SET priority = ? WHERE id = ?", priority, section.ID)
		if err != nil {
			slog.Warn("Failed to update section priority", "user", user, "section", sectionName, "error", err)
		} else {
			section.Priority = priority
		}
	}

	return section, nil
}

// GetSection returns user's section of that name, or sql.ErrNoRows when they
// have none.
func (db *DB) GetSection(user, sectionName string) (*Section, error) {
	var section Section
	err := db.conn.QueryRow(
		"SELECT id, user_login, section_name, priority FROM sections WHERE user_login = ? AND section_name = ?",
		user, sectionName,
	).Scan(&section.ID, &section.UserLogin, &section.SectionName, &section.Priority)

	if err != nil {
		return nil, err
	}
	return &section, nil
}

// GetSectionsForUser returns the sections of one user's dashboard, in display
// order: priority, then name.
func (db *DB) GetSectionsForUser(user string) ([]*Section, error) {
	return db.querySections(
		"SELECT id, user_login, section_name, priority FROM sections WHERE user_login = ? ORDER BY priority ASC, section_name ASC",
		user,
	)
}

// GetAllSections returns every section in the database, every user's, grouped
// by user and in display order within each. It is for whole-database tooling;
// anything showing a dashboard wants GetSectionsForUser.
func (db *DB) GetAllSections() ([]*Section, error) {
	return db.querySections("SELECT id, user_login, section_name, priority FROM sections ORDER BY user_login ASC, priority ASC, section_name ASC")
}

func (db *DB) querySections(query string, args ...any) ([]*Section, error) {
	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sections []*Section
	for rows.Next() {
		var section Section
		if err := rows.Scan(&section.ID, &section.UserLogin, &section.SectionName, &section.Priority); err != nil {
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

// SectionRef names a section the way workflows address one: by the user whose
// dashboard it is on and its name. Section ids would not do, since a section a
// workflow is about to write into may not have been created yet.
type SectionRef struct {
	User string
	Name string
}

// ReleaseStaleWorkflowOwnership strips ownership entries that the running
// configuration no longer backs. owned maps each live workflow's ownership key
// (the entries items.workflows holds) to the section that workflow writes
// into; an entry survives only if its key is in the map AND the item lives in
// that section — the same user's section of the same name. Anything else is a
// leftover from a workflow that was deleted from the config, re-pointed at a
// different section, or belonged to a user who is gone.
//
// Without this, such an item is immortal: its owning workflow never runs again,
// so nothing ever expires it (the TTL sweep in ProcessPRsDB only looks at
// sections it is running against, and only at items it owns), and
// PruneOrphanedItems skips it because its ownership list is not empty. A dead
// name in the list also pins items in sections that are still live, since the
// list stays non-empty after the surviving workflows release their claims.
//
// spareServer leaves the items on the server's own dashboard (user "") as they
// are, whatever owned says: what a caller passes when the config file has no
// workflows, which may as well be a config that lost them as one that never
// had any.
//
// Returns the number of items whose ownership list changed. Callers must not
// pass an empty map when the configuration merely failed to load: that releases
// every item in the database.
func (db *DB) ReleaseStaleWorkflowOwnership(owned map[string]SectionRef, spareServer bool) (int64, error) {
	type ownershipUpdate struct {
		id        int64
		workflows string
	}

	// The read is scoped to its own function so the cursor is closed before the
	// updates run: SQLite does not want a write transaction opened underneath an
	// open read.
	collect := func() ([]ownershipUpdate, error) {
		query := `SELECT i.id, COALESCE(i.workflows, '[]'), s.user_login, s.section_name
			 FROM items i JOIN sections s ON s.id = i.section_id`
		if spareServer {
			query += ` WHERE s.user_login != ''`
		}
		rows, err := db.conn.Query(query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		updates := []ownershipUpdate{}
		for rows.Next() {
			var id int64
			var workflowsJSON string
			var lives SectionRef
			if err := rows.Scan(&id, &workflowsJSON, &lives.User, &lives.Name); err != nil {
				return nil, err
			}
			owners := decodeWorkflowList(workflowsJSON)
			kept := make([]string, 0, len(owners))
			for _, owner := range owners {
				if section, configured := owned[owner]; configured && section == lives {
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
// in keep. Sections outlive the config otherwise: nothing removes the row when
// a workflow is deleted, and the renderer reads every section of a dashboard,
// so a retired section keeps rendering as an empty heading. Configured
// sections are kept even when empty, since GetOrCreateSection would recreate
// them on the next cycle anyway.
//
// A keep entry spares only that user's section of that name: another user's
// empty section of the same name is retired all the same. spareServer spares
// every section of the server's own dashboard, as for
// ReleaseStaleWorkflowOwnership.
func (db *DB) DeleteEmptySectionsNotIn(keep []SectionRef, spareServer bool) (int64, error) {
	// One statement, so an item written between finding a section empty and
	// deleting it cannot be taken down by the ON DELETE CASCADE.
	query := "DELETE FROM sections WHERE id NOT IN (SELECT section_id FROM items)"
	if spareServer {
		query += " AND user_login != ''"
	}
	args := []any{}
	if len(keep) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("(?, ?),", len(keep)), ",")
		query += " AND (user_login, section_name) NOT IN (VALUES " + placeholders + ")"
		for _, ref := range keep {
			args = append(args, ref.User, ref.Name)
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
	return db.queryItems(
		"SELECT id, section_id, identifier, status, title, details_json, tags, ttl, COALESCE(created_at, CURRENT_TIMESTAMP), COALESCE(workflows, '[]') FROM items WHERE section_id = ? ORDER BY id",
		sectionID,
	)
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

// GetAllItems returns every item in the database, every user's. It is for
// whole-database tooling; anything showing a dashboard wants GetItemsForUser.
func (db *DB) GetAllItems() ([]*Item, error) {
	return db.queryItems(
		"SELECT id, section_id, identifier, status, title, details_json, tags, ttl, COALESCE(created_at, CURRENT_TIMESTAMP), COALESCE(workflows, '[]') FROM items ORDER BY section_id, id",
	)
}

// GetItemsForUser returns the items in one user's sections, ordered like
// GetAllItems.
func (db *DB) GetItemsForUser(user string) ([]*Item, error) {
	return db.queryItems(
		`SELECT i.id, i.section_id, i.identifier, i.status, i.title, i.details_json, i.tags, i.ttl, COALESCE(i.created_at, CURRENT_TIMESTAMP), COALESCE(i.workflows, '[]')
		 FROM items i JOIN sections s ON s.id = i.section_id
		 WHERE s.user_login = ?
		 ORDER BY i.section_id, i.id`,
		user,
	)
}

// queryItems runs a query selecting the item columns GetAllItems does, in its
// order, and scans the rows.
func (db *DB) queryItems(query string, args ...any) ([]*Item, error) {
	rows, err := db.conn.Query(query, args...)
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

// HasItem reports whether any section lists the item — any user's, as the
// PR caches it decides about are shared by every dashboard. Identifiers are
// matched without regard to case, since GitHub doesn't treat owner and repo
// names as case-sensitive either.
func (db *DB) HasItem(identifier string) (bool, error) {
	var count int
	err := db.conn.QueryRow(
		"SELECT COUNT(*) FROM items WHERE identifier = ? COLLATE NOCASE",
		identifier,
	).Scan(&count)
	return count > 0, err
}

// UpdateItemSummary rewrites the status, title and tags of every row listing
// the item, in whichever sections it is in — every user's dashboard alike, as
// the three are the PR's own — leaving its details and workflow ownership
// alone. It returns how many rows it changed.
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

// Local comments are draft review comments, kept here until the review is
// submitted. They are one user's drafts: the methods acting on a PR's drafts
// or on a single draft take the user acting, and touch only that user's rows.
// GetAllLocalComments and DeleteAllLocalComments are whole-database tooling.

// InsertLocalComment stores a new draft comment of user's.
func (db *DB) InsertLocalComment(user, owner, repo string, number int, filename string, position int64, body *string, replyToID *int64) (LocalComment, error) {
	stmt, err := db.conn.Prepare("INSERT INTO LocalComment (user_login, owner, repo, number, filename, position, body, reply_to_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		slog.Error("Failed to prepare statement", "error", err)
		return LocalComment{}, err
	}
	defer stmt.Close()

	// Execute the insertion
	res, err := stmt.Exec(user, owner, repo, number, filename, position, body, replyToID)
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
		ID: id, UserLogin: user, Owner: owner, Repo: repo, Number: number, Filename: filename, Position: position, Body: body, ReplyToID: replyToID,
	}, nil
}

// InsertFeedback stores user's feedback on a PR, replacing any they left
// before.
func (db *DB) InsertFeedback(user, owner, repo string, number int, body *string) error {
	stmt, err := db.conn.Prepare(
		`INSERT INTO Feedback (user_login, owner, repo, number, body) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(user_login, owner, repo, number) DO UPDATE SET
			body = excluded.body`,
	)
	if err != nil {
		slog.Error("Failed to prepare feedback statement", "error", err)
		return err
	}
	defer stmt.Close()

	_, err = stmt.Exec(user, owner, repo, number, body)
	if err != nil {
		slog.Error("Failed to execute feedback insertion", "error", err)
		return err
	}
	return nil
}

// GetFeedback returns user's feedback on a PR, or "" when they have left none.
func (db *DB) GetFeedback(user, owner, repo string, number int) (string, error) {
	var body string
	err := db.conn.QueryRow(
		`SELECT COALESCE(body, '') FROM Feedback WHERE user_login = ? AND owner = ? AND repo = ? AND number = ?`,
		user, owner, repo, number,
	).Scan(&body)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return body, nil
}

// GetAllLocalComments returns every draft in the database, every user's. It is
// for whole-database tooling.
func (db *DB) GetAllLocalComments() ([]LocalComment, error) {
	return db.queryLocalComments("SELECT id, user_login, owner, repo, number, filename, position, body, reply_to_id FROM LocalComment")
}

// GetLocalCommentsForPR returns user's drafts on a PR.
func (db *DB) GetLocalCommentsForPR(user, owner, repo string, number int) ([]LocalComment, error) {
	return db.queryLocalComments(
		"SELECT id, user_login, owner, repo, number, filename, position, body, reply_to_id FROM LocalComment WHERE user_login = ? AND owner = ? AND repo = ? AND number = ? ORDER BY id",
		user, owner, repo, number,
	)
}

func (db *DB) queryLocalComments(query string, args ...any) ([]LocalComment, error) {
	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var comments []LocalComment
	for rows.Next() {
		var comment LocalComment
		if err := rows.Scan(&comment.ID, &comment.UserLogin, &comment.Owner, &comment.Repo, &comment.Number, &comment.Filename, &comment.Position, &comment.Body, &comment.ReplyToID); err != nil {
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

// DeleteLocalCommentsForPR discards user's drafts on a PR.
func (db *DB) DeleteLocalCommentsForPR(user, owner, repo string, number int) error {
	_, err := db.conn.Exec("DELETE FROM LocalComment WHERE user_login = ? AND owner = ? AND repo = ? AND number = ?", user, owner, repo, number)
	return err
}

// UpdateLocalComment replaces the body of one of user's drafts. It returns
// ErrNotFound, changing nothing, when no draft of user's has that id —
// including when the id is another user's: the id comes from the client, and
// must not let one user edit another's drafts.
func (db *DB) UpdateLocalComment(user string, id int64, body string) error {
	res, err := db.conn.Exec("UPDATE LocalComment SET body = ? WHERE id = ? AND user_login = ?", body, id, user)
	return requireOneRow(res, err)
}

// DeleteLocalComment discards one of user's drafts, with UpdateLocalComment's
// ErrNotFound for an id that isn't theirs.
func (db *DB) DeleteLocalComment(user string, id int64) error {
	res, err := db.conn.Exec("DELETE FROM LocalComment WHERE id = ? AND user_login = ?", id, user)
	return requireOneRow(res, err)
}

// requireOneRow turns a write that matched no row into ErrNotFound.
func requireOneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetPullRequest returns the cached diff of owner/repo#prNumber and the head
// SHA it is for.
func (db *DB) GetPullRequest(owner, repo string, prNumber int) (string, string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var body string
	var sha string
	// A PR accumulates one row per head SHA it has ever had (the UNIQUE key
	// includes latest_sha). Order by rowid DESC so we return the most recently
	// written row — i.e. the current head SHA — rather than an arbitrary (often
	// stale) one. Without this, a bare LIMIT 1 could hand back an old SHA's diff
	// or an empty placeholder row.
	err := db.conn.QueryRow(
		"SELECT body, latest_sha FROM PullRequests WHERE owner = ? AND repo = ? AND pr_number = ? ORDER BY rowid DESC LIMIT 1",
		owner, repo, prNumber,
	).Scan(&body, &sha)

	if err == sql.ErrNoRows {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	return body, sha, nil
}

// FindPRNumbersBySHA returns the PRs in owner/repo that have ever had sha as
// their head, by the rows cached for them. It is how a commit status, which
// names a commit but no PR, is traced back to the PRs it reports on.
func (db *DB) FindPRNumbersBySHA(owner, repo, sha string) ([]int, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	rows, err := db.conn.Query(
		"SELECT DISTINCT pr_number FROM PullRequests WHERE owner = ? AND repo = ? AND latest_sha = ? ORDER BY pr_number",
		owner, repo, sha,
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
func (db *DB) GetPullRequestSHAs(owner, repo string, prNumber int) (headSHA, baseSHA string, err error) {
	owner, repo = foldOwnerRepo(owner, repo)
	err = db.conn.QueryRow(
		"SELECT latest_sha, base_sha FROM PullRequests WHERE owner = ? AND repo = ? AND pr_number = ? ORDER BY rowid DESC LIMIT 1",
		owner, repo, prNumber,
	).Scan(&headSHA, &baseSHA)

	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return
}

func (db *DB) UpsertPullRequest(owner, repo string, prNumber int, latestSha, baseSha, body string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	// Never overwrite a cached diff with an empty body. The workflow writes a
	// SHA-only placeholder row (empty body) for PRs whose section doesn't need
	// the diff, purely so CI/SHA lookups work. Clobbering the real diff with ""
	// here would silently poison the cache and force a miss on the next review
	// open, so keep the existing body when the incoming one is empty.
	_, err := db.conn.Exec(
		`INSERT INTO PullRequests (owner, repo, pr_number, latest_sha, base_sha, body)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number, latest_sha) DO UPDATE SET
			body = CASE WHEN excluded.body != '' THEN excluded.body ELSE body END,
			base_sha = excluded.base_sha`,
		owner, repo, prNumber, latestSha, baseSha, body,
	)
	return err
}

func (db *DB) GetPRComments(owner, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var commentsJSON string
	err := db.conn.QueryRow(
		"SELECT comments_json FROM PRComments WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&commentsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return commentsJSON, nil
}

func (db *DB) UpsertPRComments(owner, repo string, prNumber int, commentsJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO PRComments (owner, repo, pr_number, comments_json)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			comments_json = excluded.comments_json`,
		owner, repo, prNumber, commentsJSON,
	)
	return err
}

func (db *DB) DeletePRComments(owner, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		"DELETE FROM PRComments WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	return err
}

// GetPRCommentCountsByAuthor counts the comments in a PR's cached PRComments
// entry, keyed by author login ("" for a comment without one). The entry holds
// the review comments and the conversation comments together, so the counts
// add up to the total GitHub's pull request list shows beside a PR. SQLite does
// the counting, so totalling every PR on the review list never decodes their
// comment JSON in Go. A PR with no cached comments returns an empty map.
func (db *DB) GetPRCommentCountsByAuthor(owner, repo string, prNumber int) (map[string]int, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	rows, err := db.conn.Query(
		`SELECT COALESCE(json_extract(c.value, '$.user.login'), ''), COUNT(*)
		 FROM PRComments p, json_each(p.comments_json) c
		 WHERE p.owner = ? AND p.repo = ? AND p.pr_number = ? AND c.type = 'object'
		 GROUP BY 1`,
		owner, repo, prNumber,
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

func (db *DB) DeletePullRequests(owner, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		"DELETE FROM PullRequests WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	return err
}

func (db *DB) GetRequestedReviewers(owner, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var reviewersJSON string
	err := db.conn.QueryRow(
		"SELECT reviewers_json FROM RequestedReviewers WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&reviewersJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return reviewersJSON, nil
}

func (db *DB) UpsertRequestedReviewers(owner, repo string, prNumber int, reviewersJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO RequestedReviewers (owner, repo, pr_number, reviewers_json)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			reviewers_json = excluded.reviewers_json`,
		owner, repo, prNumber, reviewersJSON,
	)
	return err
}

func (db *DB) GetCIStatus(owner, repo string, prNumber int, sha string) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var statusJSON string
	err := db.conn.QueryRow(
		"SELECT status_json FROM CIStatus WHERE owner = ? AND repo = ? AND pr_number = ? AND sha = ?",
		owner, repo, prNumber, sha,
	).Scan(&statusJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return statusJSON, nil
}

func (db *DB) UpsertCIStatus(owner, repo string, prNumber int, sha, statusJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO CIStatus (owner, repo, pr_number, sha, status_json)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number, sha) DO UPDATE SET
			status_json = excluded.status_json`,
		owner, repo, prNumber, sha, statusJSON,
	)
	return err
}

func (db *DB) GetPRMetadataCache(owner string, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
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
	owner, repo = foldOwnerRepo(owner, repo)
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
	owner, repo = foldOwnerRepo(owner, repo)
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
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`UPDATE PRMetadataCache SET release_status = ? WHERE owner = ? AND repo = ? AND pr_number = ?`,
		releaseStatus, owner, repo, prNumber,
	)
	return err
}

func (db *DB) DeletePRMetadataCache(owner string, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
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

func (db *DB) GetPRReviews(owner, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var reviewsJSON string
	err := db.conn.QueryRow(
		"SELECT reviews_json FROM PRReviews WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&reviewsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return reviewsJSON, nil
}

func (db *DB) UpsertPRReviews(owner, repo string, prNumber int, reviewsJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO PRReviews (owner, repo, pr_number, reviews_json)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			reviews_json = excluded.reviews_json`,
		owner, repo, prNumber, reviewsJSON,
	)
	return err
}

func (db *DB) DeletePRReviews(owner, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		"DELETE FROM PRReviews WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	return err
}

func (db *DB) GetPRCommits(owner, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var commitsJSON string
	err := db.conn.QueryRow(
		"SELECT commits_json FROM PRCommits WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&commitsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return commitsJSON, nil
}

func (db *DB) UpsertPRCommits(owner, repo string, prNumber int, commitsJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO PRCommits (owner, repo, pr_number, commits_json)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			commits_json = excluded.commits_json`,
		owner, repo, prNumber, commitsJSON,
	)
	return err
}

func (db *DB) DeletePRCommits(owner, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		"DELETE FROM PRCommits WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	return err
}

// Review-thread resolution state comes from GitHub's GraphQL API (the REST API
// does not expose it), so it gets its own cache alongside the other PR caches.

func (db *DB) GetPRReviewThreads(owner, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var threadsJSON string
	err := db.conn.QueryRow(
		"SELECT threads_json FROM PRReviewThreads WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&threadsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return threadsJSON, nil
}

func (db *DB) UpsertPRReviewThreads(owner, repo string, prNumber int, threadsJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO PRReviewThreads (owner, repo, pr_number, threads_json)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			threads_json = excluded.threads_json`,
		owner, repo, prNumber, threadsJSON,
	)
	return err
}

func (db *DB) DeletePRReviewThreads(owner, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		"DELETE FROM PRReviewThreads WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	return err
}

// Who reacted to a comment is a fetch of its own (the comment lists report
// per-emoji totals but not the logins behind them), so reactions get their own
// cache rather than being folded into the comment and review rows. Keeping them separate lets a
// thumbs-up refresh without rewriting a comment cache whose contents have not
// changed.

func (db *DB) GetPRReactions(owner, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var reactionsJSON string
	err := db.conn.QueryRow(
		"SELECT reactions_json FROM PRReactions WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&reactionsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return reactionsJSON, nil
}

func (db *DB) UpsertPRReactions(owner, repo string, prNumber int, reactionsJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO PRReactions (owner, repo, pr_number, reactions_json)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			reactions_json = excluded.reactions_json`,
		owner, repo, prNumber, reactionsJSON,
	)
	return err
}

func (db *DB) DeletePRReactions(owner, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		"DELETE FROM PRReactions WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	)
	return err
}

// GetPRTeamReviews returns the cached required-team review statuses for a PR as
// JSON. An empty string means no row: the difference between "this PR has never
// had its teams resolved" and "this PR has no required teams" (which caches as
// "[]") is what stops the workflow re-asking GitHub for the request history on
// every cycle.
func (db *DB) GetPRTeamReviews(owner, repo string, prNumber int) (string, error) {
	owner, repo = foldOwnerRepo(owner, repo)
	var teamsJSON string
	err := db.conn.QueryRow(
		"SELECT teams_json FROM PRTeamReviews WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
	).Scan(&teamsJSON)

	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return teamsJSON, nil
}

func (db *DB) UpsertPRTeamReviews(owner, repo string, prNumber int, teamsJSON string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO PRTeamReviews (owner, repo, pr_number, teams_json, updated_at)
		 VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			teams_json = excluded.teams_json,
			updated_at = CURRENT_TIMESTAMP`,
		owner, repo, prNumber, teamsJSON,
	)
	return err
}

func (db *DB) DeletePRTeamReviews(owner, repo string, prNumber int) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		"DELETE FROM PRTeamReviews WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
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
func (db *DB) RecordPRMergeability(owner, repo string, prNumber int, headSHA, state string) error {
	owner, repo = foldOwnerRepo(owner, repo)
	_, err := db.conn.Exec(
		`INSERT INTO PRMergeability (owner, repo, pr_number, head_sha, state)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(owner, repo, pr_number) DO UPDATE SET
			state = CASE
				WHEN excluded.state = 'unknown' AND excluded.head_sha = PRMergeability.head_sha
				THEN PRMergeability.state
				ELSE excluded.state
			END,
			head_sha = excluded.head_sha`,
		owner, repo, prNumber, headSHA, state,
	)
	return err
}

// GetPRMergeability returns the mergeability recorded for a PR and the head SHA
// it was recorded for, or two empty strings when none has been.
func (db *DB) GetPRMergeability(owner, repo string, prNumber int) (state, headSHA string, err error) {
	owner, repo = foldOwnerRepo(owner, repo)
	err = db.conn.QueryRow(
		"SELECT state, head_sha FROM PRMergeability WHERE owner = ? AND repo = ? AND pr_number = ?",
		owner, repo, prNumber,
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
