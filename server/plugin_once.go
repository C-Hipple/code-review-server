package server

import (
	"crs/ai"
	"crs/config"
	"crs/subprocess"
	"crs/utils"
	"errors"
)

// This file is the server's way of running a plugin, for a program that has no
// server: cmd/validate_reviewers runs the review plugins on past PRs through
// it, so what it measures is what the dashboard gets.

// PluginPR is a PR to run a plugin on, as the server would read it from its
// caches.
type PluginPR struct {
	Owner string
	Repo  string
	// Diff is the PR's diff as RenderDiff gives it.
	Diff     string
	Metadata PRMetadata
}

// RenderDiff is a PR's diff, given as its forge has it, the way the server
// hands it to clients, plugins and AI features: test files last.
func RenderDiff(raw string) string {
	parsed, _ := utils.Parse(raw)
	if parsed == nil {
		return raw
	}
	return formatDiff(parsed, "", "", 0, "")
}

// RunPluginOnce runs a plugin on pr as the server makes a run that a section
// asks for: the same command line, which extraArgs end, the same environment
// and the same time limit. It returns what the plugin printed and stores
// nothing. A plugin that starts a job to be polled (an intermediate response)
// fails: only the server waits for those.
func RunPluginOnce(plugin config.Plugin, pr PluginPR, extraArgs ...string) (subprocess.Output, error) {
	metadata, err := pluginMetadataJSON(pr.Metadata)
	if err != nil {
		return subprocess.Output{}, err
	}
	args := pluginArgs(plugin, pr.Owner, pr.Repo, pr.Metadata.Number, PluginCallExplicit, pluginInputs{
		diff: pr.Diff, comments: "[]", metadata: string(metadata), branch: pr.Metadata.HeadRef,
	})
	out, err := runPluginProcess(plugin, append(args, extraArgs...))
	if err == nil && ParsePluginOutput(out.Stdout).Intermediate() {
		err = errors.New("the plugin started a long-running job, which only the server waits for")
	}
	return out, err
}

// PluginCheck is a plugin's finished run (its status, ai.StatusSuccess or
// ai.StatusError, and its result) as the auto-approve decision reads it.
func PluginCheck(name, status, result string) ai.PluginCheck {
	parsed := ParsePluginOutput(result)
	check := ai.PluginCheck{Name: name, Status: status, BodyType: parsed.Body.BodyType, Body: parsed.Body.BodyContent}
	for _, a := range parsed.Annotations {
		check.Annotations = append(check.Annotations, ai.Annotation(a))
	}
	if rating := pluginRating(status, parsed); rating != nil {
		check.Rating, check.Notes = rating.Rating, rating.Notes
	}
	return check
}
