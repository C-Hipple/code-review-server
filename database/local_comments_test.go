package database

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestLocalCommentsRecordTheHeadTheyAreWrittenOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	// A database from before the column, with a comment in it.
	old, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`
		CREATE TABLE LocalComment (id INTEGER PRIMARY KEY, owner TEXT NOT NULL, repo TEXT NOT NULL,
			number INTEGER NOT NULL, filename TEXT NOT NULL, position INTEGER NOT NULL, body TEXT, reply_to_id INTEGER);
		INSERT INTO LocalComment (owner, repo, number, filename, position, body) VALUES ('acme', 'widgets', 42, 'a.go', 1, 'old')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	db, err := NewDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	body := "new"
	for _, sha := range []string{"sha-1", "sha-2"} {
		if err := db.UpsertPullRequest(42, "widgets", sha, "", "diff at "+sha); err != nil {
			t.Fatal(err)
		}
		if c, err := db.InsertLocalComment("acme", "widgets", 42, "a.go", 1, &body, nil); err != nil || c.HeadSHA != sha {
			t.Errorf("inserted comment = %+v, %v; want it on %s", c, err, sha)
		}
	}

	for name, read := range map[string]func() ([]LocalComment, error){
		"GetAllLocalComments":   db.GetAllLocalComments,
		"GetLocalCommentsForPR": func() ([]LocalComment, error) { return db.GetLocalCommentsForPR("acme", "widgets", 42) },
	} {
		comments, err := read()
		if err != nil || len(comments) != 3 {
			t.Fatalf("%s = %+v, %v", name, comments, err)
		}
		for i, want := range []string{"", "sha-1", "sha-2"} {
			if comments[i].HeadSHA != want {
				t.Errorf("%s[%d].HeadSHA = %q, want %q", name, i, comments[i].HeadSHA, want)
			}
		}
	}
	if diff, err := db.GetPullRequestDiffAt(42, "widgets", "sha-1"); err != nil || diff != "diff at sha-1" {
		t.Errorf("the diff at an earlier head = %q, %v", diff, err)
	}
}
