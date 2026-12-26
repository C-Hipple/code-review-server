package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// builtinLabels is what the reviews of this repository's own pull requests
// found. docs/validators.md draws on it too.
//
//go:embed labels.json
var builtinLabels []byte

// labelFile says what the reviews of past pull requests found, to compare the
// plugins' ratings with.
type labelFile struct {
	Repo string `json:"repo"`
	// About says where the labels come from, for the report to repeat.
	About string      `json:"about"`
	PRs   []labeledPR `json:"prs"`
}

// labeledPR is one pull request and what its review found. Without findings,
// the review passed it.
type labeledPR struct {
	Number int `json:"number"`
	// Head is the commit the findings are about, which the plugins are run on.
	// Empty means the one the first review looked at.
	Head     string    `json:"head,omitempty"`
	Findings []finding `json:"findings"`
}

type finding struct {
	Severity string `json:"severity"` // severitySerious or severityMinor
	// Kind sorts findings by what it would take to catch them: "security",
	// "concurrency", "ui", ...
	Kind string `json:"kind"`
	// For is the plugin that should have caught it, when it is one's job.
	For  string `json:"for,omitempty"`
	File string `json:"file,omitempty"`
	What string `json:"what"`
	// Later marks a finding about code that isn't in Head yet: a fix for an
	// earlier finding brought it in. Nothing run on Head can find it, so it
	// doesn't count.
	Later bool `json:"later,omitempty"`
}

const (
	severitySerious = "serious"
	severityMinor   = "minor"
)

// level is how bad the worst finding is.
type level int

const (
	levelNone level = iota
	levelMinor
	levelSerious
)

func (l level) String() string { return [...]string{"nothing", "minor", "serious"}[l] }

// loadLabels reads the label file at path, or the built-in one when path is
// empty and it is about repo. Without either, the pull requests have no labels.
func loadLabels(path, repo string) (labelFile, error) {
	data := builtinLabels
	if path != "" {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return labelFile{}, err
		}
	}
	labels, err := parseLabels(data)
	switch {
	case err != nil:
		return labelFile{}, fmt.Errorf("reading the labels: %w", err)
	case strings.EqualFold(labels.Repo, repo):
		return labels, nil
	case path != "":
		return labelFile{}, fmt.Errorf("the labels in %s are about %s, not %s", path, labels.Repo, repo)
	}
	return labelFile{}, nil
}

func parseLabels(data []byte) (labelFile, error) {
	var labels labelFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&labels); err != nil {
		return labels, err
	}
	seen := map[int]bool{}
	for _, pr := range labels.PRs {
		if pr.Number <= 0 || seen[pr.Number] {
			return labels, fmt.Errorf("pull request number %d is missing, or there twice", pr.Number)
		}
		seen[pr.Number] = true
		for _, f := range pr.Findings {
			if f.Severity != severitySerious && f.Severity != severityMinor {
				return labels, fmt.Errorf("#%d: severity %q is neither %q nor %q", pr.Number, f.Severity, severitySerious, severityMinor)
			}
		}
	}
	return labels, nil
}

// pr is the label of a pull request, nil without one.
func (l labelFile) pr(number int) *labeledPR {
	for i := range l.PRs {
		if l.PRs[i].Number == number {
			return &l.PRs[i]
		}
	}
	return nil
}

// covers reports whether any finding is for plugin: without one, there is
// nothing to score it on.
func (l labelFile) covers(plugin string) bool {
	for _, pr := range l.PRs {
		if pr.level(plugin) > levelNone {
			return true
		}
	}
	return false
}

// level is how bad the worst thing the review found is, counting only what is
// for plugin, or everything when it is empty.
func (pr labeledPR) level(plugin string) level {
	worst := levelNone
	for _, f := range pr.present() {
		switch {
		case plugin != "" && f.For != plugin:
		case f.Severity == severitySerious:
			return levelSerious
		default:
			worst = levelMinor
		}
	}
	return worst
}

// present are the findings that are there to be found at Head.
func (pr labeledPR) present() []finding {
	var present []finding
	for _, f := range pr.Findings {
		if !f.Later {
			present = append(present, f)
		}
	}
	return present
}
