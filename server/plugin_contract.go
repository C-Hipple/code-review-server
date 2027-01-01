package server

import (
	"crs/config"
	"crs/database"
	"crs/internal/pluginkit"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Plugin response contract
//
// Plugins historically wrote free-form text to stdout and clients rendered it
// verbatim. A plugin may now instead emit a JSON document matching the
// contract below, which lets it declare how its body should be rendered,
// attach line-level annotations to the PR diff, and say how ready the PR is to
// be approved without a full review:
//
//	{
//	  "body": {
//	    "body_type": "markdown",
//	    "body_content": "This is the response."
//	  },
//	  "annotations": [
//	    {"filename": "test.py", "line": 75, "severity": "warning", "content": "this line looks wrong"}
//	  ],
//	  "auto_approve": {"rating": "concerns", "notes": "Have a look at the new endpoint."}
//	}
//
// Output that does not match the contract — non-JSON output, JSON without a
// body object, or an unknown body_type — is treated as legacy output and
// wrapped as {"body_type": "markdown", "body_content": <raw output>} with no
// annotations, so existing plugins keep working unchanged.
//
// auto_approve is optional: a plugin that leaves it out says nothing about
// approving the PR. One that is there without a rating the contract knows
// (pluginkit.Ratings) reads as concerns, since dropping it would let a typo
// pass a PR (readAutoApprove).
//
// A plugin that starts a long external job can answer before it finishes with
// an intermediate response, "result_state": "intermediate", optionally with a
// "poll_token" naming the job. The server stores it as a run still in
// progress and runs the plugin again every pluginPollInterval with
// --call-type poll and --poll-token, until an answer isn't intermediate (see
// plugin_polling.go). Its body is optional: one that is missing or doesn't
// parse is an empty markdown body, rather than the raw output.

const (
	BodyTypeMarkdown = "markdown"
	BodyTypeHTML     = "html"

	// ResultStateFinal is a response that ends the plugin's run: what any
	// output that doesn't declare result_state is.
	ResultStateFinal = "final"
	// ResultStateIntermediate is a response saying the plugin's work is still
	// going: the server polls the plugin until it gives a final one.
	ResultStateIntermediate = "intermediate"
)

// PluginBody is the renderable portion of a plugin response.
type PluginBody struct {
	// BodyType is either "markdown" or "html".
	BodyType    string `json:"body_type"`
	BodyContent string `json:"body_content"`
}

// PluginAnnotation anchors a plugin remark to a line of a file in the PR.
// Filename and Line are required for an annotation to be kept; Severity and
// Content are free-form.
type PluginAnnotation struct {
	Filename string `json:"filename"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Content  string `json:"content"`
}

// PluginAutoApprove is a plugin's own say on how ready the PR is to be
// approved without a full review, going by what it checks.
type PluginAutoApprove struct {
	// Rating is pass, concerns or block (pluginkit.Ratings), and nothing else
	// once parsed.
	Rating string `json:"rating"`
	// Notes say why, in markdown; they can be empty.
	Notes string `json:"notes"`
}

// PluginResponse is the parsed form of a plugin's stdout.
type PluginResponse struct {
	Body        PluginBody         `json:"body"`
	Annotations []PluginAnnotation `json:"annotations"`
	// AutoApprove is nil when the plugin says nothing about approving the PR,
	// and on an intermediate response, whose work isn't done.
	AutoApprove *PluginAutoApprove `json:"auto_approve,omitempty"`
	// ResultState is ResultStateIntermediate for an intermediate response,
	// and ResultStateFinal for anything else.
	ResultState string `json:"result_state"`
	// PollToken is what an intermediate response asked to be handed back on
	// the next poll (--poll-token); empty otherwise.
	PollToken string `json:"poll_token,omitempty"`
}

// Intermediate reports whether the response is an intermediate one: the
// plugin's work is still going, and the server polls it for the result.
func (r PluginResponse) Intermediate() bool {
	return r.ResultState == ResultStateIntermediate
}

// rawPluginResponse mirrors PluginResponse with a pointer body so parsing can
// tell "no body key" apart from an empty one.
type rawPluginResponse struct {
	Body        *PluginBody        `json:"body"`
	Annotations []PluginAnnotation `json:"annotations"`
	// AutoApprove is read on its own (readAutoApprove), so that one of the
	// wrong shape doesn't cost the plugin its body.
	AutoApprove json.RawMessage `json:"auto_approve"`
	ResultState string          `json:"result_state"`
	PollToken   string          `json:"poll_token"`
}

// ParsePluginOutput parses raw plugin stdout against the response contract.
// Output that doesn't conform is returned whole as a markdown body with no
// annotations, unless it is an intermediate response, whose body is optional
// (empty when missing or unparseable). Annotations missing a filename or a
// positive line number are dropped, since they can't be anchored to the diff.
func ParsePluginOutput(raw string) PluginResponse {
	fallback := PluginResponse{
		Body:        PluginBody{BodyType: BodyTypeMarkdown, BodyContent: raw},
		Annotations: []PluginAnnotation{},
		ResultState: ResultStateFinal,
	}

	var parsed rawPluginResponse
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return fallback
	}
	response := PluginResponse{
		Body:        PluginBody{BodyType: BodyTypeMarkdown},
		Annotations: []PluginAnnotation{},
		ResultState: ResultStateFinal,
	}
	if strings.EqualFold(strings.TrimSpace(parsed.ResultState), ResultStateIntermediate) {
		response.ResultState = ResultStateIntermediate
		response.PollToken = parsed.PollToken
	}

	var bodyType string
	if parsed.Body != nil {
		bodyType = strings.ToLower(strings.TrimSpace(parsed.Body.BodyType))
	}
	switch {
	case bodyType == BodyTypeMarkdown || bodyType == BodyTypeHTML:
		response.Body = PluginBody{BodyType: bodyType, BodyContent: parsed.Body.BodyContent}
	case !response.Intermediate():
		return fallback
	}

	for _, a := range parsed.Annotations {
		if a.Filename == "" || a.Line < 1 {
			continue
		}
		response.Annotations = append(response.Annotations, a)
	}
	if !response.Intermediate() {
		response.AutoApprove = readAutoApprove(parsed.AutoApprove)
	}
	return response
}

// readAutoApprove reads a response's auto_approve section, nil when there is
// none. A section without a rating the contract knows — a typo, another
// vocabulary, the wrong shape — reads as concerns, its notes saying so: the
// plugin meant to judge the PR, and what it said can't be taken for a pass.
func readAutoApprove(raw json.RawMessage) *PluginAutoApprove {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var section PluginAutoApprove
	// A field of the wrong type leaves the others read, and its own empty.
	_ = json.Unmarshal(raw, &section)
	section.Notes = strings.TrimSpace(section.Notes)
	given := strings.TrimSpace(section.Rating)
	section.Rating = strings.ToLower(given)
	if slices.Contains(pluginkit.Ratings, section.Rating) {
		return &section
	}
	why := "The plugin gave no rating"
	if given != "" {
		why = fmt.Sprintf("The plugin rated it %q, which isn't one of %s", given, strings.Join(pluginkit.Ratings, ", "))
	}
	section.Rating = pluginkit.RatingConcerns
	section.Notes = strings.TrimSpace(why + ", so it counts as " + section.Rating + ". " + section.Notes)
	return &section
}

// pluginRating is what a stored result says about approving the PR: its
// auto_approve section, nil unless the run succeeded. One that failed may have
// printed a rating on its way, for work it didn't finish.
func pluginRating(status string, parsed PluginResponse) *PluginAutoApprove {
	if status != pluginStatusSuccess {
		return nil
	}
	return parsed.AutoApprove
}

// PluginOutput is the client-facing view of a stored plugin result: the raw
// captured stdout (kept so existing clients keep working) plus the parsed
// response contract.
type PluginOutput struct {
	Result      string             `json:"result"`
	Status      string             `json:"status"`
	Body        PluginBody         `json:"body"`
	Annotations []PluginAnnotation `json:"annotations"`
	// AutoApprove is how ready the plugin says the PR is to be approved
	// without a full review; absent when it doesn't say, and unless its run
	// succeeded.
	AutoApprove *PluginAutoApprove `json:"auto_approve,omitempty"`
	// ResultState is "intermediate" while the stored result is an
	// intermediate response the server polls the plugin about (its status is
	// pending), and empty otherwise.
	ResultState string `json:"result_state,omitempty"`
}

// parsePluginOutputs converts stored plugin results to their client-facing
// view, parsing each stored result against the response contract.
func parsePluginOutputs(results map[string]database.PluginResult) map[string]PluginOutput {
	outputs := make(map[string]PluginOutput, len(results))
	for name, res := range results {
		parsed := ParsePluginOutput(res.Result)
		out := PluginOutput{
			Result:      res.Result,
			Status:      res.Status,
			Body:        parsed.Body,
			Annotations: parsed.Annotations,
			AutoApprove: pluginRating(res.Status, parsed),
		}
		if res.Status == pluginStatusPending && parsed.Intermediate() {
			out.ResultState = ResultStateIntermediate
		}
		outputs[name] = out
	}
	return outputs
}

// Annotation sources: what produced a PRAnnotation.
const (
	AnnotationSourcePlugin = "plugin"
	AnnotationSourceAI     = "ai"
)

// PRAnnotation is an annotation aggregated into a reply, tagged with what
// produced it. Source says which kind of producer that was, so a client that
// merges plugin and AI annotations can label each for what it is and AI
// output never passes for a plugin's: Plugin names the plugin when Source is
// "plugin", Feature names the AI feature when Source is "ai".
type PRAnnotation struct {
	PluginAnnotation
	Plugin  string `json:"plugin"`
	Source  string `json:"source"`
	Feature string `json:"feature,omitempty"`
}

// collectPluginAnnotations gathers the annotations from every plugin that has
// already run successfully for the PR, grouped by plugin in name order so the
// result is deterministic.
func collectPluginAnnotations(owner, repo string, number int) ([]PRAnnotation, error) {
	results, err := config.C().DB.GetPluginResults(owner, repo, number)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(results))
	for name, res := range results {
		if res.Status == "success" {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	annotations := []PRAnnotation{}
	for _, name := range names {
		for _, a := range ParsePluginOutput(results[name].Result).Annotations {
			annotations = append(annotations, PRAnnotation{PluginAnnotation: a, Plugin: name, Source: AnnotationSourcePlugin})
		}
	}
	return annotations, nil
}
