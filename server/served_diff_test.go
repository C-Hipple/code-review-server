package server

import (
	"crs/config"
	"crs/utils"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// servedLine is a line of testdata/served_diff/lines.json: one line of the
// diff in served.diff, the position a comment on it is posted at, and its
// numbers in the files before and after the change.
type servedLine struct {
	File     string `json:"file"`
	Position int    `json:"position"`
	Old      int    `json:"old"`
	New      int    `json:"new"`
	Text     string `json:"text"`
}

// TestServedDiffFixture is the server's half of a check that the web client
// reads the diff the server writes. testdata/served_diff has a diff as GitHub
// sends it (github.diff), the text the server serves for it (served.diff) and
// what each line of that is (lines.json). This holds the server to the last
// two; bun_client/frontend/src/served_diff.test.ts holds the web client's
// parser to them. A change to how a diff is served fails here first: update
// the files, and the web client's test says whether it still reads them.
func TestServedDiffFixture(t *testing.T) {
	config.SetC(config.Config{})
	read := func(name string) string {
		t.Helper()
		content, err := os.ReadFile(filepath.Join("testdata", "served_diff", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	diff, err := utils.Parse(read("github.diff"))
	if err != nil {
		t.Fatal(err)
	}

	if served, want := formatDiff(diff, "acme", "widgets", 7, "sha"), read("served.diff"); served != want {
		t.Errorf("the server serves\n%s\nwant served.diff:\n%s", served, want)
	}

	var want []servedLine
	if err := json.Unmarshal([]byte(read("lines.json")), &want); err != nil {
		t.Fatal(err)
	}
	var got []servedLine
	for _, file := range diff.Files {
		eachDiffRow(file, func(pos int, line *utils.DiffLine) {
			l := servedLine{File: file.NewName, Position: pos, Text: line.Render()}
			l.Text = l.Text[:len(l.Text)-1] // the newline
			// The server numbers an unchanged line in the new file only.
			if line.Mode == utils.REMOVED {
				l.Old = line.Number
			} else {
				l.New = line.Number
			}
			got = append(got, l)
		})
	}
	if len(got) != len(want) {
		t.Errorf("%d lines, want %d", len(got), len(want))
	}
	for i := range min(len(got), len(want)) {
		if want[i].New != 0 {
			want[i].Old = 0
		}
		if got[i] != want[i] {
			t.Fatalf("line %d is %+v, want %+v", i+1, got[i], want[i])
		}
	}
}
