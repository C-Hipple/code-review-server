package forge

import "testing"

func TestParsePRRef(t *testing.T) {
	want := PRRef{Owner: "acme", Repo: "widgets", Number: 42}
	for _, arg := range []string{
		"acme/widgets/42",
		"acme/widgets#42",
		"https://github.com/acme/widgets/pull/42",
		"https://github.com/acme/widgets/pull/42/files#diff-1",
		" https://github.com/acme/widgets/pull/42/\n",
	} {
		if got, err := ParsePRRef(arg); err != nil || got != want {
			t.Errorf("ParsePRRef(%q) = %v, %v; want %v", arg, got, err, want)
		}
	}
	for _, arg := range []string{"", "42", "acme/widgets", "acme/widgets/x", "/widgets/42", "acme/widgets/42/files", "https://github.com/acme/widgets"} {
		if got, err := ParsePRRef(arg); err == nil {
			t.Errorf("ParsePRRef(%q) = %v, want an error", arg, got)
		}
	}
}
