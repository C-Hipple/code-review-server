package main

import "crs/internal/reviewkit"

// security_check reviews a PR for the security problems it introduces, on the
// engine the other reviewers use (reviewkit): a markdown report, an annotation
// on each line that causes one, and a rating (docs/review_plugins.md).
func main() {
	reviewkit.Main(func(reviewkit.Input) (reviewkit.Reviewer, error) { return securityReviewer(), nil })
}
