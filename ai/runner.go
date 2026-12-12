package ai

import (
	"context"
	"crs/config"
	"crs/llm"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// DefaultTimeout bounds one feature run, model calls included, unless the
// feature asks for another (TimeoutProvider). It matches the plugin timeout.
const DefaultTimeout = 5 * time.Minute

// MaxAutomaticRuns caps how many automatic runs execute at once, across every
// feature. Automatic runs are fan-out work — a workflow cycle can update many
// PRs at once — and each may cost a model call, so they queue; a run a client
// asked for never waits behind them, not even behind a queued run for the same
// PR and feature, which it takes the place of.
const MaxAutomaticRuns = 2

// Stages the runner attributes failures to, beside llm's call stages.
const (
	// StageInput means the PR's inputs could not be assembled.
	StageInput = "input"
	// StageFeature means the feature itself failed outside any model call.
	StageFeature = "feature"
)

// Runner runs features for PRs: it decides whether a stored result already
// answers, keeps one run per PR and feature in flight, stores what a run
// produced and writes its call log entry.
type Runner struct {
	registry *Registry
	// NewProvider builds the provider a run's config chose. Tests replace it.
	NewProvider func(choice config.AIProviderChoice) (Provider, error)
	// NewDecider builds the decider for the same choice. Tests replace it.
	NewDecider func(choice config.AIProviderChoice) (Decider, error)

	// OnChange, when set, is told each time a feature's output for a PR
	// changes as a read of it would see: a run is claimed (pending, queued
	// for a slot included) and the run's result is stored (its status). It is
	// called on the claiming caller's goroutine or the run's, and must not
	// block. The server sets it to notify subscribed clients.
	OnChange func(owner, repo string, number int, feature, status string)

	slots chan struct{}
	mu    sync.Mutex
	runs  map[string]*claimedRun // runKey -> the run claimed for it; guarded by mu
}

// claimedRun is a run the runner has claimed for a PR and feature: queued while
// a fan-out run waits for its slot, started from then on (and from the start
// for a run someone asked for). There is at most one per PR and feature.
type claimedRun struct {
	started bool
	// overtaken is closed when a run someone asked for takes the place of this
	// one while it is queued: that run stores the result this one would have.
	overtaken chan struct{}
}

func NewRunner(registry *Registry) *Runner {
	return &Runner{
		registry:    registry,
		NewProvider: NewProvider,
		NewDecider:  NewDecider,
		slots:       make(chan struct{}, MaxAutomaticRuns),
		runs:        make(map[string]*claimedRun),
	}
}

// Registry is the set of features the runner runs.
func (r *Runner) Registry() *Registry { return r.registry }

// DefaultRunner runs the built-in features. The server's RPCs and post-update
// hooks share it, so they share its in-flight tracking and automatic-run cap.
var DefaultRunner = NewRunner(DefaultRegistry)

// Job asks for one feature to run for one PR.
type Job struct {
	Owner   string
	Repo    string
	Number  int
	Feature string
	Trigger Trigger
	// SHA and Digest are the PR's current inputs as the DB caches have them,
	// read up front so deciding whether to run needs no GitHub round trip.
	// Digest is the discussion's; the runner swaps in CodeOnlyDigest for a
	// code-only feature.
	// The stored result is keyed by the Request that Build returns, which may
	// have refreshed a cache on the way.
	SHA    string
	Digest string
	// Build assembles the full request. It runs on the job's goroutine, once the
	// run has a slot, and may reach GitHub on a cache miss.
	Build func(ctx context.Context) (Request, error)
}

// Outcome says what the runner did with a job.
type Outcome string

const (
	// OutcomeStarted means a run was started (or, for RunSync, completed).
	OutcomeStarted Outcome = "started"
	// OutcomeUpToDate means the stored result already covers the job's inputs.
	OutcomeUpToDate Outcome = "up-to-date"
	// OutcomeAlreadyRunning means a run for the same PR and feature is in
	// flight; its result lands where this one's would have.
	OutcomeAlreadyRunning Outcome = "already-running"
	// OutcomeDisabled means config does not enable the feature — or, for an
	// automatic job, does not enable it to run automatically.
	OutcomeDisabled Outcome = "disabled"
	// OutcomeUnknown means no feature is registered under the job's ID.
	OutcomeUnknown Outcome = "unknown-feature"
)

// claim is a job the runner accepted, with the config it runs under.
type claim struct {
	job      Job
	feature  Feature
	mode     string
	provider config.AIProviderChoice
	run      *claimedRun
}

// Dispatch starts job on its own goroutine and returns at once, unless it
// needn't run at all (see Outcome).
func (r *Runner) Dispatch(job Job) Outcome {
	c, outcome := r.claim(job)
	if outcome != OutcomeStarted {
		return outcome
	}
	go r.execute(c)
	return OutcomeStarted
}

// RunSync is Dispatch without the goroutine: when it starts a run, it returns
// once the result is stored.
func (r *Runner) RunSync(job Job) Outcome {
	c, outcome := r.claim(job)
	if outcome != OutcomeStarted {
		return outcome
	}
	r.execute(c)
	return OutcomeStarted
}

// Running reports whether a run of feature is in flight for the PR — queued
// for an automatic slot included.
func (r *Runner) Running(owner, repo string, number int, feature string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.runs[runKey(owner, repo, number, feature)]
	return ok
}

func runKey(owner, repo string, number int, feature string) string {
	return fmt.Sprintf("%s/%s#%d:%s", owner, repo, number, feature)
}

func (r *Runner) claim(job Job) (claim, Outcome) {
	f, ok := r.registry.Get(job.Feature)
	if !ok {
		return claim{}, OutcomeUnknown
	}
	cfg := config.C()
	entry, _ := cfg.AIFeatureSettings(job.Feature)
	if !entry.Enabled || (job.Trigger == TriggerAutomatic && !entry.Automatic) {
		return claim{}, OutcomeDisabled
	}
	job.Digest = KeyDigest(f, job.Digest)
	if job.Trigger != TriggerRerun && storedCovers(cfg, job) {
		return claim{}, OutcomeUpToDate
	}
	run, ok := r.claimRun(runKey(job.Owner, job.Repo, job.Number, job.Feature), job.Trigger.fanOut())
	if !ok {
		return claim{}, OutcomeAlreadyRunning
	}
	r.changed(job, StatusPending)
	return claim{job: job, feature: f, mode: resolveMode(f, entry), provider: cfg.AIProviderFor(entry), run: run}, OutcomeStarted
}

// claimRun claims the PR and feature's run, unless one is claimed already. A
// fan-out run is claimed queued: it waits for a slot before it starts. A run
// someone asked for starts at once, and takes the place of a fan-out run still
// waiting for its slot rather than waiting behind the whole queue for it.
func (r *Runner) claimRun(key string, fanOut bool) (*claimedRun, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.runs[key]; ok {
		if cur.started || fanOut {
			return nil, false
		}
		close(cur.overtaken)
	}
	run := &claimedRun{started: !fanOut, overtaken: make(chan struct{})}
	r.runs[key] = run
	return run, true
}

// startRun starts a queued run that got its slot, unless a requested run
// overtook it meanwhile.
func (r *Runner) startRun(key string, run *claimedRun) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs[key] != run {
		return false
	}
	run.started = true
	return true
}

// finishRun lets go of a run's claim, unless another run holds it by now.
func (r *Runner) finishRun(key string, run *claimedRun) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs[key] == run {
		delete(r.runs, key)
	}
}

// storedCovers reports whether the stored result was computed from exactly
// the job's inputs — the same head SHA and the same discussion digest.
func storedCovers(cfg config.Config, job Job) bool {
	if cfg.DB == nil || job.SHA == "" {
		return false
	}
	stored, ok, err := cfg.DB.GetAIResult(job.Owner, job.Repo, job.Number, job.Feature)
	if err != nil || !ok {
		return false
	}
	if stored.SHA != job.SHA || stored.InputHash != job.Digest {
		return false
	}
	// A failed run is retried when someone asks for the feature. The automatic
	// and section paths leave it until the inputs change, so an outage isn't
	// retried on every page load.
	return stored.Status != StatusError || job.Trigger.fanOut()
}

func (r *Runner) execute(c claim) {
	job := c.job
	key := runKey(job.Owner, job.Repo, job.Number, job.Feature)
	defer r.finishRun(key, c.run)
	// Logged before an automatic run waits for its slot, so a queued run shows
	// up when it was triggered rather than when it got to go.
	slog.Info("AI feature run triggered", "feature", c.feature.ID(), "repo", job.Repo, "pr", job.Number,
		"trigger", job.Trigger, "mode", c.mode, "provider", c.provider.Provider, "sha", job.SHA)
	if job.Trigger.fanOut() {
		select {
		case r.slots <- struct{}{}:
		case <-c.run.overtaken:
			slog.Debug("AI feature run overtaken by a requested one while queued", "feature", c.feature.ID(), "repo", job.Repo, "pr", job.Number)
			return
		}
		defer func() { <-r.slots }()
		if !r.startRun(key, c.run) {
			slog.Debug("AI feature run overtaken by a requested one while queued", "feature", c.feature.ID(), "repo", job.Repo, "pr", job.Number)
			return
		}
	}

	timeout := DefaultTimeout
	if tp, ok := c.feature.(TimeoutProvider); ok && tp.Timeout() > 0 {
		timeout = tp.Timeout()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	start := time.Now()
	model := &lazyProvider{build: func() (Provider, error) { return r.NewProvider(c.provider) }}
	decider := &lazyDecider{build: func() (Decider, error) { return r.NewDecider(c.provider) }}
	sha, digest := job.SHA, job.Digest

	var result Result
	req, err := buildRequest(ctx, job)
	if err != nil {
		err = &llm.CallError{Stage: StageInput, Err: fmt.Errorf("assembling the PR's inputs: %w", err)}
	} else {
		req.Digest = KeyDigest(c.feature, req.Digest)
		sha, digest = req.HeadSHA, req.Digest
		req.Trigger = job.Trigger
		req.Mode = c.mode
		req.Model = model
		req.Decider = decider
		if c.mode == config.AIModeAgent {
			req.Agent = NewProviderAgent(model)
		}
		result, err = runFeature(ctx, c.feature, req)
	}
	duration := time.Since(start)

	runLog := result.Log
	status := result.Status
	if status == "" {
		status = StatusSuccess
	}
	if err != nil {
		status = StatusError
		result = Result{Body: Body{
			BodyType:    BodyMarkdown,
			BodyContent: fmt.Sprintf("**%s failed.**\n\n%v", c.feature.Name(), err),
		}}
	}
	status = store(job, status, result, sha, digest)
	// The result is readable from here on; don't keep reporting it as pending
	// while the log entry is written.
	r.finishRun(key, c.run)
	r.changed(job, status)

	entry := llm.CallReport{
		Title:           "AI Feature Run",
		Time:            start,
		Repo:            job.Repo,
		PRNumber:        job.Number,
		SHA:             sha,
		Trigger:         string(job.Trigger),
		Purpose:         fmt.Sprintf("ai:%s (%s)", c.feature.ID(), c.mode),
		Input:           runLog.Input,
		Duration:        duration,
		ResponseBytes:   model.responseBytes,
		Warnings:        runLog.Warnings,
		Parsed:          runLog.Parsed,
		ResponseSnippet: runLog.ResponseSnippet,
	}
	entry.Provider, entry.Model = whatAnswered(c.provider, model, decider)
	entry.Call = describeCalls(model, decider, duration)
	switch {
	case err != nil:
		entry.Stage, entry.Err = StageFeature, err
		var callErr *llm.CallError
		if errors.As(err, &callErr) {
			entry.Stage = callErr.Stage
		}
	case status == StatusInsufficientInput:
		entry.Status = "INSUFFICIENT-INPUT"
	}
	llm.AppendCallReport(entry)

	attrs := []any{"feature", c.feature.ID(), "repo", job.Repo, "pr", job.Number, "trigger", job.Trigger,
		"status", status, "sha", sha, "model_calls", model.calls, "decision_calls", decider.calls,
		"duration_ms", duration.Milliseconds()}
	if err != nil {
		slog.Error("AI feature run failed", append(attrs, "stage", entry.Stage, "error", err)...)
		return
	}
	slog.Info("AI feature run finished", attrs...)
}

// whatAnswered names the provider and model for a run's call log entry: the
// one that answered — the model, else the decider — or, when neither could be
// built, the configured provider and why. A decider whose provider simply has
// no decisions API isn't a failure when the model stood in for it.
func whatAnswered(choice config.AIProviderChoice, model *lazyProvider, decider *lazyDecider) (provider, name string) {
	unavailable := func(err error) (string, string) { return choice.Provider, "unavailable: " + err.Error() }
	switch {
	case model.calls > 0:
		return model.Name(), model.Model()
	case decider.calls > 0:
		return decider.Name(), decider.Model()
	case model.built && model.buildErr != nil:
		return unavailable(model.buildErr)
	case decider.built && decider.buildErr != nil:
		return unavailable(decider.buildErr)
	}
	return "", ""
}

// describeCalls is the call log's Call line: the model and decisions calls a
// run made, how long it took, and what came back.
func describeCalls(model *lazyProvider, decider *lazyDecider, duration time.Duration) string {
	took := duration.Round(time.Millisecond)
	if model.calls == 0 && decider.calls == 0 {
		return fmt.Sprintf("no model call, took %s", took)
	}
	var calls, sizes []string
	if model.calls > 0 {
		calls = append(calls, fmt.Sprintf("%d model call(s)", model.calls))
		sizes = append(sizes, fmt.Sprintf("%d-byte response(s)", model.responseBytes))
	}
	if decider.calls > 0 {
		calls = append(calls, fmt.Sprintf("%d decision call(s)", decider.calls))
		sizes = append(sizes, fmt.Sprintf("%d input token(s)", decider.inputTokens))
	}
	return fmt.Sprintf("%s, took %s, %s", strings.Join(calls, " and "), took, strings.Join(sizes, ", "))
}

// buildRequest runs the job's Build, turning a panic into an error: it runs on
// a background goroutine, where an unrecovered panic would end the server.
func buildRequest(ctx context.Context, job Job) (req Request, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panicked: %v", p)
		}
	}()
	return job.Build(ctx)
}

// runFeature runs f, turning a panic into an error so one misbehaving feature
// can't take the server down with it.
func runFeature(ctx context.Context, f Feature, req Request) (res Result, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%s panicked: %v", f.ID(), p)
		}
	}()
	return f.Run(ctx, req)
}

// changed tells OnChange, if set, that job's feature output now reads status.
func (r *Runner) changed(job Job, status string) {
	if r.OnChange != nil {
		r.OnChange(job.Owner, job.Repo, job.Number, job.Feature, status)
	}
}

// store writes a run's result, keyed by the inputs it was computed from, and
// returns the status it stored it under.
func store(job Job, status string, result Result, sha, digest string) string {
	db := config.C().DB
	if db == nil {
		return status
	}
	encoded, err := result.Encode()
	if err != nil {
		slog.Error("Failed to encode AI feature result", "feature", job.Feature, "error", err)
		status = StatusError
		encoded, _ = Result{Body: Body{BodyType: BodyMarkdown,
			BodyContent: fmt.Sprintf("The result could not be encoded: %v", err)}}.Encode()
	}
	if err := db.UpsertAIResult(job.Owner, job.Repo, job.Number, job.Feature, encoded, status, sha, digest); err != nil {
		slog.Error("Failed to store AI feature result", "feature", job.Feature, "repo", job.Repo, "pr", job.Number, "error", err)
	}
	return status
}
