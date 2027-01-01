package pluginkit

import (
	"reflect"
	"testing"
)

func TestSanitizeAnnotations(t *testing.T) {
	got := SanitizeAnnotations([]Annotation{
		{Filename: "./main.go", Line: 3, Severity: "WARNING", Content: " spaced "},
		{Filename: "main.go", Line: 4, Severity: "", Content: "no severity"},
		{Filename: "", Line: 5, Severity: SeverityInfo, Content: "no file"},
		{Filename: "main.go", Line: 0, Severity: SeverityInfo, Content: "no line"},
		{Filename: "main.go", Line: 6, Severity: SeverityInfo, Content: "  "},
	})

	want := []Annotation{
		{Filename: "main.go", Line: 3, Severity: SeverityWarning, Content: "spaced"},
		{Filename: "main.go", Line: 4, Severity: SeverityInfo, Content: "no severity"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("annotations = %+v, want %+v", got, want)
	}
}

func TestSanitizeAnnotationsIsNeverNil(t *testing.T) {
	// The contract's annotations key should encode as [], not null.
	if got := SanitizeAnnotations(nil); got == nil || len(got) != 0 {
		t.Errorf("SanitizeAnnotations(nil) = %#v, want an empty slice", got)
	}
}

func TestWorseRating(t *testing.T) {
	for _, tc := range []struct{ a, b, want string }{
		{RatingPass, RatingPass, RatingPass},
		{RatingPass, RatingConcerns, RatingConcerns},
		{RatingBlock, RatingConcerns, RatingBlock},
		{RatingBlock, RatingPass, RatingBlock},
		// What isn't a rating never reads as a pass, nor hides a block.
		{"", RatingPass, RatingConcerns},
		{"great", RatingBlock, RatingBlock},
	} {
		if got := WorseRating(tc.a, tc.b); got != tc.want {
			t.Errorf("WorseRating(%q, %q) = %q, want %q", tc.a, tc.b, got, tc.want)
		}
		if got := WorseRating(tc.b, tc.a); got != tc.want {
			t.Errorf("WorseRating(%q, %q) = %q, want %q", tc.b, tc.a, got, tc.want)
		}
	}
}

func TestTrimCodeFence(t *testing.T) {
	tests := map[string]string{
		"```json\n{\"a\":1}\n```": `{"a":1}`,
		"```\n{\"a\":1}\n```":     `{"a":1}`,
		` {"a":1} `:               `{"a":1}`,
		"```no newline":           "```no newline",
	}
	for reply, want := range tests {
		if got := TrimCodeFence(reply); got != want {
			t.Errorf("TrimCodeFence(%q) = %q, want %q", reply, got, want)
		}
	}
}

func TestPRMetadataContext(t *testing.T) {
	if got := (PRMetadata{}).Context(); got != "" {
		t.Errorf("empty metadata context = %q, want empty", got)
	}
	got := PRMetadata{Title: "Add a thing", Body: "Because."}.Context()
	if got != "PR Title: Add a thing\nPR Description: Because.\n" {
		t.Errorf("context = %q", got)
	}
}
