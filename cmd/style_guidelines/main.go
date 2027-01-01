package main

import (
	"crs/internal/reviewkit"
	"flag"
)

// style_guidelines emits the plugin response contract described in
// docs/plugins.md: a markdown body holding the compliance report, an
// annotation on each line of the diff that breaks one of the user's rules, and
// a rating. The review runs on the engine the other reviewers use (reviewkit),
// over the style guide — one Markdown file or a directory of them — and the
// repository's checkout when there is one.
func main() {
	guideDir := flag.String("style-guide-dir", "", "directory of Markdown style guide files (default $"+guideDirEnv+
		", then ~/.config/style_guidelines/, then the single file ~/.config/style_guidelines.md)")
	reviewkit.Main(func(reviewkit.Input) (reviewkit.Reviewer, error) {
		guide, err := loadStyleGuide(*guideDir)
		if err != nil {
			return reviewkit.Reviewer{}, err
		}
		return styleReviewer(guide), nil
	})
}
