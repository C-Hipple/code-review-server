package main

import "crs/internal/reviewkit"

// correctness_review looks for the bugs a PR brings in: whether the change does
// what it says, and what it does in the cases nobody thought of. It runs on the
// engine the other reviewers use (reviewkit): a markdown report, an annotation
// on each line that goes wrong, and a rating (docs/review_plugins.md).
func main() {
	reviewkit.Main(func(reviewkit.Input) (reviewkit.Reviewer, error) { return correctnessReviewer(), nil })
}
