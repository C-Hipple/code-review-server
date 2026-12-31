package utils

import (
	"strings"
	"testing"
)

func TestDiffLineRenderRoundTrip(t *testing.T) {
	raw := strings.Join([]string{
		"diff --git a/holidays.json b/holidays.json",
		"index 1111111..2222222 100644",
		"--- a/holidays.json",
		"+++ b/holidays.json",
		"@@ -114,4 +114,6 @@",
		`     "2026-11-11",`,
		" ",
		`-    "2026-12-24",`,
		`+    "2026-12-25",`,
		`+    "2027-01-01",`,
		"+",
		"",
	}, "\n")

	parsed, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(parsed.Files) != 1 || len(parsed.Files[0].Hunks) != 1 {
		t.Fatalf("unexpected structure: %d files", len(parsed.Files))
	}

	var got []string
	for _, line := range parsed.Files[0].Hunks[0].WholeRange.Lines {
		got = append(got, line.Render())
	}

	want := []string{
		"     \"2026-11-11\",\n",
		" \n",
		"-    \"2026-12-24\",\n",
		"+    \"2026-12-25\",\n",
		"+    \"2027-01-01\",\n",
		"+\n",
	}

	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d:\ngot:  %q\nwant: %q", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %q, want %q", i, got[i], want[i])
		}
	}
}
