package reviewkit

import (
	"context"
	"crs/internal/pluginkit"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

// Main runs a review as a plugin: it parses the flags the server passes (the
// plugin declares any of its own first), has build make the reviewer for the
// PR, runs it and writes the plugin response to stdout. Any failure ends the
// process with an error the server stores: a review that didn't happen rates
// nothing.
func Main(build func(Input) (Reviewer, error)) {
	inputs := pluginkit.RegisterInputFlags()
	verbose := flag.Bool("verbose", false, "log each turn and tool call to stderr")
	flag.Parse()

	pr, err := inputs()
	if err == nil {
		var log io.Writer
		if *verbose {
			log = os.Stderr
		}
		err = runPlugin(pr, build, log)
	}
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}

func runPlugin(pr pluginkit.Inputs, build func(Input) (Reviewer, error), log io.Writer) error {
	model, err := pluginkit.ModelFromEnv()
	if err != nil {
		return err
	}
	in, err := newInput(pr, log)
	if err != nil {
		return err
	}
	reviewer, err := build(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	result, err := reviewer.Run(ctx, model, in)
	if err != nil {
		return fmt.Errorf("%w (with %s)", err, model)
	}
	if result.validationErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: validating the findings: %v\n", result.validationErr)
	}
	return pluginkit.EncodeResponse(os.Stdout, result.Response(model.String()))
}

// newInput is what the server passed, ready to review. Missing metadata or a
// missing checkout only make for a narrower review; a missing diff leaves
// nothing to do.
func newInput(pr pluginkit.Inputs, log io.Writer) (Input, error) {
	if pr.Diff == "" {
		return Input{}, errors.New("no diff provided (set IncludeDiff = true)")
	}
	metadata, err := pr.Metadata()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
	}
	in := Input{Diff: pr.Diff, Metadata: metadata, Log: log}
	if in.Workspace, err = pluginkit.WorkspaceFor(metadata); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: %v; reviewing the diff alone\n", err)
		in.Workspace = nil
	}
	return in, nil
}
