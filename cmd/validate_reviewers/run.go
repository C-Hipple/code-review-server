package main

import (
	"cmp"
	"context"
	"crs/ai"
	"crs/config"
	"crs/decisions"
	"crs/internal/pluginkit"
	"crs/server"
	"crs/subprocess"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// plugin is a reviewer to check.
type plugin struct {
	name string // as a label's "for" and the report know it
	path string // its program
	hash string // of the program: a changed prompt is another plugin
	args []string
}

// preparePlugins builds the plugins named from this repository's cmd/, or
// takes the program itself where a path is given.
func preparePlugins(ctx context.Context, names []string, bin string) ([]plugin, error) {
	var plugins []plugin
	for _, name := range names {
		p := plugin{name: filepath.Base(name), path: name}
		if p.name == name {
			p.path = filepath.Join(bin, name)
			p.args = []string{"--verbose"} // the transcript, to see how it got to a rating
			// Neither the directory nor the commit goes into the program, so
			// the same source always makes the same one.
			build := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-o", p.path, "crs/cmd/"+name)
			if out, err := build.CombinedOutput(); err != nil {
				return nil, fmt.Errorf("building %s, which takes a checkout of code-review-server to run in (or name a program by its path): %w\n%s", name, err, out)
			}
		}
		program, err := os.ReadFile(p.path)
		if err != nil {
			return nil, err
		}
		p.hash = digest(string(program))
		plugins = append(plugins, p)
	}
	return plugins, nil
}

// backend is what answers the plugins, or the auto-approve decision.
type backend struct {
	provider, model string
	// decider and generator reach it; tests put their own in.
	decider   func(config.AIProviderChoice) (ai.Decider, error)
	generator func(config.AIProviderChoice) (ai.Provider, error)
}

func (b backend) String() string {
	if b.model == "" {
		return b.provider
	}
	return b.provider + ", " + b.model
}

// ready reports what is missing to call it, an API key usually.
func (b backend) ready() error {
	_, err := pluginkit.NewModel(b.provider, b.model)
	return err
}

func (b backend) choice() config.AIProviderChoice {
	return config.AIProviderChoice{Provider: b.provider, Model: b.model}
}

// pluginRun is one plugin's answer on one pull request.
type pluginRun struct {
	Result  string  `json:"result"` // what the plugin printed
	Seconds float64 `json:"seconds"`

	report string // the file holding its report, to read
	err    error  // why there is no answer
}

// runner runs plugins and decisions, keeping every answer in dir so that a
// second run only asks for what it doesn't have.
type runner struct {
	repo      repository
	backend   backend // the plugins'
	decision  backend // the verdict's
	plugins   []plugin
	prompts   []string // the reviewer's guidance for the decision
	results   string   // directory of the answers
	checkouts string   // directory the pull requests are checked out in
}

// names are the plugins', for a report's heading or its columns.
func (r runner) names() []string {
	var names []string
	for _, p := range r.plugins {
		names = append(names, p.name)
	}
	return names
}

// raters says what the ratings and the verdict are from.
func (r runner) raters() string {
	plugins := strings.Join(r.names(), ", ")
	if r.decision.String() != r.backend.String() {
		plugins += " with " + r.backend.String()
	}
	return plugins + " and the auto-approve verdict with " + r.decision.String()
}

// input is what every plugin is run with on a pull request.
func (r runner) input(pr pullRequest) server.PluginPR {
	return server.PluginPR{
		Owner: r.repo.owner,
		Repo:  r.repo.name,
		Diff:  server.RenderDiff(pr.Diff),
		// As it stood when it was up for review: open, and not a word of what
		// became of it.
		Metadata: server.PRMetadata{
			Number: pr.Number, Title: pr.Title, Author: pr.Author, Body: pr.Body, URL: pr.URL, State: "open",
			BaseRef: pr.BaseRef, HeadRef: pr.HeadRef, CreatedAt: pr.Created,
			ChangedFiles: pr.Files, Additions: pr.Additions, Deletions: pr.Deletions,
			Labels: []string{}, Assignees: []string{}, Reviewers: []string{}, RequestedTeams: []string{},
			ApprovedBy: []string{}, ChangesRequestedBy: []string{}, CommentedBy: []string{},
			WorktreePath: filepath.Join(r.checkouts, pr.id()),
		},
	}
}

// answerFile is where a plugin's answer on a pull request is kept, without an
// extension. Its name changes with everything the answer depends on.
func (r runner) answerFile(p plugin, pr pullRequest) string {
	in := r.input(pr)
	in.Metadata.WorktreePath = "" // where it is checked out is all this says
	metadata, _ := json.Marshal(in.Metadata)
	key := digest(p.hash, r.backend.provider, r.backend.model, pr.Head, in.Diff, string(metadata))
	return filepath.Join(r.results, pr.id(), p.name+"-"+key)
}

func (r runner) answered(p plugin, pr pullRequest) bool {
	_, err := os.Stat(r.answerFile(p, pr) + ".json")
	return err == nil
}

// run is the plugin's answer on a pull request, which has to be checked out
// unless it has answered before.
func (r runner) run(p plugin, pr pullRequest) pluginRun {
	file := r.answerFile(p, pr)
	answer, err := remember(file+".json", func() (pluginRun, error) {
		started := time.Now()
		out, err := server.RunPluginOnce(config.Plugin{
			Name: p.name, Command: p.path, IncludeDiff: true, IncludeHeaders: true, IncludeBranch: true,
			Provider: r.backend.provider, Model: r.backend.model,
		}, r.input(pr), p.args...)
		log := out.Stderr
		if err != nil {
			err = whyFailed(err, out)
			log += out.Stdout // no report will show it
		}
		if log != "" {
			if err := writeFile(file+".log", log); err != nil {
				return pluginRun{}, err
			}
		}
		if err != nil {
			return pluginRun{}, err
		}
		if err := writeFile(file+".md", server.ParsePluginOutput(out.Stdout).Body.BodyContent+"\n"); err != nil {
			return pluginRun{}, err
		}
		return pluginRun{Result: out.Stdout, Seconds: time.Since(started).Seconds()}, nil
	})
	answer.report, answer.err = file+".md", err
	return answer
}

// decisionTimeout is far more than a decision takes.
const decisionTimeout = 3 * time.Minute

// decide asks for the auto-approve verdict on a pull request, given its
// plugins' answers, as the server does for one in a section with AutoApprove.
func (r runner) decide(ctx context.Context, pr pullRequest, checks []ai.PluginCheck) (ai.AutoApproveReport, error) {
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	memory := remembered{backend: r.decision, dir: filepath.Join(r.results, pr.id())}
	result, err := ai.AutoApprove{}.Run(ctx, ai.Request{
		Owner: r.repo.owner, Repo: r.repo.name, Number: pr.Number, HeadSHA: pr.Head,
		Diff:        server.RenderDiff(pr.Diff),
		AutoApprove: &ai.AutoApproveInput{Sections: []string{"Validation"}, Prompts: r.prompts, Checks: checks},
		Decider:     memory,
		Model:       memory,
	})
	if err != nil {
		return ai.AutoApproveReport{}, err
	}
	report, ok := result.Report.(ai.AutoApproveReport)
	if !ok {
		return report, errors.New("no verdict: " + result.Body.BodyContent)
	}
	return report, nil
}

// remembered is a backend for an AI feature that asks no question twice.
type remembered struct {
	backend backend
	dir     string
}

var (
	_ ai.Decider  = remembered{}
	_ ai.Provider = remembered{}
)

func (m remembered) Name() string  { return m.backend.provider }
func (m remembered) Model() string { return m.backend.model }

func (m remembered) Decide(ctx context.Context, req decisions.Request) (*decisions.Response, error) {
	asked, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return remember(m.file(string(asked)), func() (*decisions.Response, error) {
		decider, err := m.backend.decider(m.backend.choice())
		if err != nil {
			return nil, err
		}
		return decider.Decide(ctx, req)
	})
}

func (m remembered) Generate(ctx context.Context, prompt string) (string, error) {
	return remember(m.file(prompt), func() (string, error) {
		generator, err := m.backend.generator(m.backend.choice())
		if err != nil {
			return "", err
		}
		return generator.Generate(ctx, prompt)
	})
}

func (m remembered) file(asked string) string {
	return filepath.Join(m.dir, "verdict-"+digest(m.backend.provider, m.backend.model, asked)+".json")
}

// remember returns the answer kept in the file at path, or asks for it and
// keeps it there. A failure isn't kept, so the next run asks again.
func remember[T any](path string, ask func() (T, error)) (T, error) {
	var kept T
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &kept) == nil {
		return kept, nil
	}
	answer, err := ask()
	if err != nil {
		return answer, err
	}
	data, err := json.MarshalIndent(answer, "", "  ")
	if err != nil {
		return answer, err
	}
	return answer, writeFile(path, string(data)+"\n")
}

// writeFile writes a file whole or not at all, making its directory.
func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// digest is a short name for the parts, each with its length so that no two
// lists of parts run together alike.
func digest(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// whyFailed adds to the error what the failed plugin said of it, which can be
// an API's whole answer: that goes on one line, and is cut.
func whyFailed(err error, out subprocess.Output) error {
	said := []rune(cmp.Or(oneLine(out.Stdout), oneLine(out.Stderr)))
	if len(said) == 0 {
		return err
	}
	const most = 300
	if len(said) > most {
		said = append(said[:most], '…')
	}
	return fmt.Errorf("%w: %s", err, string(said))
}
