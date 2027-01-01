package pluginkit_test

// The contract as the server reads it. These live outside the package
// because the server imports it (its built-in chat agent runs on the kit).

import (
	"bytes"
	"crs/internal/pluginkit"
	"crs/server"
	"reflect"
	"strings"
	"testing"
)

// TestEncodedResponseMatchesContract runs what a plugin writes to stdout
// through the server's parser, which is what decides whether a plugin speaks
// the contract or gets treated as legacy output.
func TestEncodedResponseMatchesContract(t *testing.T) {
	response := pluginkit.MarkdownResponse("- <b>bold</b> & terse", []pluginkit.Annotation{
		{Filename: "server/plugins.go", Line: 11, Severity: pluginkit.SeverityWarning, Content: "looks wrong"},
	})

	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, response); err != nil {
		t.Fatalf("pluginkit.EncodeResponse: %v", err)
	}
	if strings.Contains(out.String(), "\\u003c") {
		t.Error("stdout escaped HTML, which makes the stored raw result unreadable")
	}

	parsed := server.ParsePluginOutput(out.String())
	if parsed.Body.BodyType != server.BodyTypeMarkdown {
		t.Errorf("parsed body type = %q, want %q", parsed.Body.BodyType, server.BodyTypeMarkdown)
	}
	if parsed.Body.BodyContent != "- <b>bold</b> & terse" {
		t.Errorf("parsed body = %q", parsed.Body.BodyContent)
	}
	want := []server.PluginAnnotation{
		{Filename: "server/plugins.go", Line: 11, Severity: pluginkit.SeverityWarning, Content: "looks wrong"},
	}
	if !reflect.DeepEqual(parsed.Annotations, want) {
		t.Errorf("parsed annotations = %+v, want %+v", parsed.Annotations, want)
	}
}

// TestAutoApproveSectionMatchesContract checks that the server reads the kit's
// ratings as they are, and that a response without a section carries no trace
// of one.
func TestAutoApproveSectionMatchesContract(t *testing.T) {
	for _, rating := range pluginkit.Ratings {
		var out bytes.Buffer
		response := pluginkit.MarkdownResponse("Report", nil).WithAutoApprove(rating, " Look at `<b>`.\n")
		if err := pluginkit.EncodeResponse(&out, response); err != nil {
			t.Fatalf("pluginkit.EncodeResponse: %v", err)
		}
		want := &server.PluginAutoApprove{Rating: rating, Notes: "Look at `<b>`."}
		if parsed := server.ParsePluginOutput(out.String()); !reflect.DeepEqual(parsed.AutoApprove, want) {
			t.Errorf("parsed %+v, want %+v", parsed.AutoApprove, want)
		}
	}

	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, pluginkit.MarkdownResponse("Done", nil)); err != nil {
		t.Fatalf("pluginkit.EncodeResponse: %v", err)
	}
	if strings.Contains(out.String(), "auto_approve") {
		t.Errorf("a response that rates nothing carries the section: %s", out.String())
	}
}

// TestIntermediateResponseMatchesContract checks that the server reads an
// intermediate response as one, with its token and body.
func TestIntermediateResponseMatchesContract(t *testing.T) {
	token := `{"job": 7, "requested": true}`
	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, pluginkit.IntermediateResponse("Started [job 7](https://ci.example/7)", token)); err != nil {
		t.Fatalf("pluginkit.EncodeResponse: %v", err)
	}

	parsed := server.ParsePluginOutput(out.String())
	if !parsed.Intermediate() || parsed.PollToken != token {
		t.Errorf("parsed state %q, token %q; want intermediate with %q", parsed.ResultState, parsed.PollToken, token)
	}
	if parsed.Body.BodyType != server.BodyTypeMarkdown || parsed.Body.BodyContent != "Started [job 7](https://ci.example/7)" {
		t.Errorf("parsed body = %+v", parsed.Body)
	}
}

// TestFinalResponseSaysNothingOfPolling checks that a final response leaves
// result_state and poll_token out, so a plugin that never polls writes what it
// always has.
func TestFinalResponseSaysNothingOfPolling(t *testing.T) {
	var out bytes.Buffer
	if err := pluginkit.EncodeResponse(&out, pluginkit.MarkdownResponse("Done", nil)); err != nil {
		t.Fatalf("pluginkit.EncodeResponse: %v", err)
	}
	for _, key := range []string{"result_state", "poll_token"} {
		if strings.Contains(out.String(), key) {
			t.Errorf("a final response carries %q: %s", key, out.String())
		}
	}
	if pluginkit.MarkdownResponse("Done", nil).Intermediate() {
		t.Error("a final response reads as intermediate")
	}
	if parsed := server.ParsePluginOutput(out.String()); parsed.Intermediate() {
		t.Error("the server reads a final response as intermediate")
	}
}
