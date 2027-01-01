package main

import "crs/internal/reviewkit"

// architecture_review judges whether a PR is built well: whether this is how
// the change should be made in this codebase. It runs on the engine the other
// reviewers use (reviewkit): a markdown report, an annotation on each line that
// should be built differently, and a rating (docs/review_plugins.md).
func main() {
	reviewkit.Main(func(in reviewkit.Input) (reviewkit.Reviewer, error) { return architectureReviewer(in), nil })
}
