package ai

import (
	"context"
	"crs/config"
	"crs/decisions"
	"crs/llm"
	"errors"
	"fmt"
)

// Decider is the decisions seam: typed questions about one input in,
// calibrated answers out (see the decisions package). Where Provider hands a
// feature text to parse, a Decider hands it probabilities to branch on, so a
// feature whose question has a fixed set of answers — yes or no, one of some
// options, a level on a scale — asks one rather than prompting for a line and
// parsing it.
//
// Errors are *llm.CallError values attributed to the stage that failed, like a
// Provider's.
type Decider interface {
	// Name identifies the API, e.g. "gemini".
	Name() string
	// Model identifies the decisions model, e.g. "gemini-decision-1".
	Model() string
	Decide(ctx context.Context, req decisions.Request) (*decisions.Response, error)
}

// NewDecider builds the decider for the provider config chose. A provider with
// no decisions API — the command provider, and any API the decisions package
// has no driver for yet — fails at stage client-init with an error matching
// decisions.ErrUnsupportedProvider, so a feature that can also answer through
// its Provider knows to (see ReviewEase).
//
// Every API's decisions model is its default: Gemini's is gemini-decision-1,
// as its generative model is pinned to gemini-flash-latest. The feature's
// Model names a generative model, so it doesn't reach here; a provider whose
// decisions models are picked by name will need a setting of its own.
func NewDecider(choice config.AIProviderChoice) (Decider, error) {
	if choice.Provider == config.AIProviderCommand {
		return nil, &llm.CallError{Stage: llm.StageClientInit,
			Err: fmt.Errorf("%w: the command provider runs a program, which has none", decisions.ErrUnsupportedProvider)}
	}
	client, err := decisions.New(choice.Provider, "")
	if err != nil {
		return nil, &llm.CallError{Stage: llm.StageClientInit, Err: err}
	}
	return &clientDecider{client: client}, nil
}

// clientDecider adapts a decisions.Client to the Decider seam, attributing its
// failures to the call log's stages.
type clientDecider struct {
	client decisions.Client
}

func (d *clientDecider) Name() string  { return d.client.Provider() }
func (d *clientDecider) Model() string { return d.client.Model() }

func (d *clientDecider) Decide(ctx context.Context, req decisions.Request) (*decisions.Response, error) {
	resp, err := d.client.Decide(ctx, req)
	if err == nil {
		return resp, nil
	}
	var apiErr *decisions.APIError
	switch {
	case ctx.Err() != nil:
		return nil, &llm.CallError{Stage: llm.StageTimeout, Err: err}
	case errors.Is(err, decisions.ErrInvalidRequest):
		// The feature asked something the API can't take: its bug, not the
		// API's.
		return nil, &llm.CallError{Stage: StageFeature, Err: err}
	case errors.As(err, &apiErr):
		return nil, &llm.CallError{Stage: llm.StageHTTPStatus, Err: err}
	case errors.Is(err, decisions.ErrBlocked):
		return nil, &llm.CallError{Stage: llm.StageEmptyResponse, Err: err}
	case errors.Is(err, decisions.ErrDecode):
		return nil, &llm.CallError{Stage: llm.StageDecode, Err: err}
	default:
		return nil, &llm.CallError{Stage: llm.StageRequest, Err: err}
	}
}

// lazyDecider is the Decider a feature's Request carries. Like lazyProvider, it
// builds the configured decider on first use — a feature that never asks a
// question never needs one — and records every call for the run's call log
// entry.
type lazyDecider struct {
	build func() (Decider, error)

	built    bool
	inner    Decider
	buildErr error

	calls       int
	inputTokens int
}

func (d *lazyDecider) decider() (Decider, error) {
	if !d.built {
		d.built = true
		d.inner, d.buildErr = d.build()
	}
	return d.inner, d.buildErr
}

// Name and Model are empty until the decider has been built, as a
// lazyProvider's are.
func (d *lazyDecider) Name() string {
	if d.inner == nil {
		return ""
	}
	return d.inner.Name()
}

func (d *lazyDecider) Model() string {
	if d.inner == nil {
		return ""
	}
	return d.inner.Model()
}

func (d *lazyDecider) Decide(ctx context.Context, req decisions.Request) (*decisions.Response, error) {
	inner, err := d.decider()
	if err != nil {
		return nil, err
	}
	d.calls++
	resp, err := inner.Decide(ctx, req)
	if resp != nil {
		d.inputTokens += resp.Usage.InputTokens
	}
	return resp, err
}
