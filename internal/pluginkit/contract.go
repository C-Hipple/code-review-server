// Package pluginkit holds the pieces a plugin binary in this repo needs to
// speak the plugin response contract described in docs/plugins.md: a body the
// client renders, line-level annotations anchored to the head side of the PR's
// diff, and, from a plugin that judges the PR, how ready it is to be approved
// without a full review (Response.WithAutoApprove). A plugin that starts a
// long external job can answer first with an
// intermediate response (IntermediateResponse). The server then polls the
// plugin with CallTypePoll until it answers with a final one.
//
// It also holds what a plugin needs to call a model: Model (Generate, Chat),
// the decisions API the server is configured with (DecisionsFromEnv), and an
// agent harness (Agent, StandardTools) that runs an agentic check — the model
// reading the checkout, searching it and its history before it answers — on
// any model with tool calling, with no other agent to install.
package pluginkit

import (
	"encoding/json"
	"io"
	"slices"
	"strings"
)

const (
	BodyTypeMarkdown = "markdown"

	SeverityInfo    = "info"
	SeverityWarning = "warning"
	SeverityError   = "error"

	// ResultStateFinal is a response that ends the run. A response without a
	// result_state is final, so a plugin never needs to say so.
	ResultStateFinal = "final"
	// ResultStateIntermediate is a response saying the plugin's work is still
	// going. The server stores it as the run still in progress, showing its
	// body, and polls the plugin about every 30 seconds with --call-type poll
	// and --poll-token until an answer is no longer intermediate.
	ResultStateIntermediate = "intermediate"
)

// The ratings an AutoApprove section can give, most favorable first. The
// server's auto-approve verdict follows them in one direction only: a rating
// can hold the verdict back, and never raises it.
const (
	// RatingPass means nothing the plugin checks stands in the way of
	// approving the PR without a full review. The verdict is then up to the
	// other checks and the decision.
	RatingPass = "pass"
	// RatingConcerns means a person should look before the PR is approved.
	// The verdict is then at most maybe.
	RatingConcerns = "concerns"
	// RatingBlock means the PR shouldn't be approved as it stands. The
	// verdict is then no.
	RatingBlock = "block"
)

// Ratings are the ratings, most favorable first.
var Ratings = []string{RatingPass, RatingConcerns, RatingBlock}

// WorseRating is the less favorable of two ratings: what two judgements of the
// same PR come to together. Anything that isn't a rating counts as
// RatingConcerns, as it does on the server, so a mistake never reads as a pass.
func WorseRating(a, b string) string {
	return Ratings[max(ratingRank(a), ratingRank(b))]
}

func ratingRank(rating string) int {
	if i := slices.Index(Ratings, rating); i >= 0 {
		return i
	}
	return slices.Index(Ratings, RatingConcerns)
}

// Body is the renderable portion of a plugin response.
type Body struct {
	BodyType    string `json:"body_type"`
	BodyContent string `json:"body_content"`
}

// Annotation anchors a remark to a line of a file in the PR.
type Annotation struct {
	Filename string `json:"filename"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Content  string `json:"content"`
}

// AutoApprove is a response's auto_approve section: how ready the PR is to be
// approved without a full review, going by what the plugin checks and nothing
// else. The auto-approve feature reads it from every check a section names,
// and clients show it beside the plugin's output.
type AutoApprove struct {
	// Rating is RatingPass, RatingConcerns or RatingBlock. The server reads
	// anything else as RatingConcerns.
	Rating string `json:"rating"`
	// Notes say why, for the person deciding: what to look at, or what was
	// checked and found in order. A sentence or two of markdown.
	Notes string `json:"notes"`
}

// Response is the document a plugin writes to stdout.
type Response struct {
	// ResultState is ResultStateIntermediate on an intermediate response, and
	// empty (final) otherwise; it is left out of the JSON when empty.
	ResultState string `json:"result_state,omitempty"`
	// PollToken is what an intermediate response asks the server to hand back
	// on the next poll in --poll-token: a job ID, say, or a small JSON
	// document with everything the poll needs. It goes on the plugin's
	// command line, so keep it small. It is ignored on a final response.
	PollToken   string       `json:"poll_token,omitempty"`
	Body        Body         `json:"body"`
	Annotations []Annotation `json:"annotations"`
	// AutoApprove is how ready the plugin says the PR is to be approved
	// without a full review; nil, and left out of the JSON, for a plugin that
	// doesn't judge that. It is ignored on an intermediate response.
	AutoApprove *AutoApprove `json:"auto_approve,omitempty"`
}

// Intermediate reports whether the response says the plugin's work is still
// going.
func (r Response) Intermediate() bool {
	return r.ResultState == ResultStateIntermediate
}

// IntermediateResponse builds an intermediate response: the plugin started work
// that will outlive its process, such as an external job. The server stores it
// as the run still in progress and shows body, a markdown note on how the
// work is doing, such as a link to the job. Then it runs the plugin again
// with --call-type poll and --poll-token set to pollToken, every 30 seconds,
// until an answer is final. On each poll the plugin answers
// IntermediateResponse again while the job runs, possibly with a new token,
// and MarkdownResponse (or any other final output) once the job is done. A
// poll that exits non-zero ends polling with an error. A plugin that wants to
// ride out a failed status check answers intermediate again instead.
func IntermediateResponse(body, pollToken string) Response {
	return Response{
		ResultState: ResultStateIntermediate,
		PollToken:   pollToken,
		Body:        Body{BodyType: BodyTypeMarkdown, BodyContent: body},
		Annotations: []Annotation{},
	}
}

// MarkdownResponse builds a response whose body is rendered as markdown,
// dropping annotations the server would drop anyway.
func MarkdownResponse(body string, annotations []Annotation) Response {
	return Response{
		Body:        Body{BodyType: BodyTypeMarkdown, BodyContent: body},
		Annotations: SanitizeAnnotations(annotations),
	}
}

// WithAutoApprove returns the response with an auto_approve section: rating is
// RatingPass, RatingConcerns or RatingBlock, and notes say why in a sentence
// or two.
//
//	pluginkit.MarkdownResponse(report, annotations).
//		WithAutoApprove(pluginkit.RatingConcerns, "Adds a dependency nobody has vetted.")
func (r Response) WithAutoApprove(rating, notes string) Response {
	r.AutoApprove = &AutoApprove{Rating: rating, Notes: strings.TrimSpace(notes)}
	return r
}

// SanitizeAnnotations drops annotations that can't be anchored (no filename,
// no positive line) or that carry no text, and normalizes the rest.
func SanitizeAnnotations(annotations []Annotation) []Annotation {
	cleaned := []Annotation{}
	for _, a := range annotations {
		a.Filename = strings.TrimPrefix(strings.TrimSpace(a.Filename), "./")
		a.Content = strings.TrimSpace(a.Content)
		a.Severity = strings.ToLower(strings.TrimSpace(a.Severity))
		if a.Filename == "" || a.Line < 1 || a.Content == "" {
			continue
		}
		if a.Severity == "" {
			a.Severity = SeverityInfo
		}
		cleaned = append(cleaned, a)
	}
	return cleaned
}

// TrimCodeFence unwraps a ```json fence, which models add when they answer in
// prose formatting despite the requested response MIME type.
func TrimCodeFence(reply string) string {
	trimmed := strings.TrimSpace(reply)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	_, after, found := strings.Cut(trimmed, "\n")
	if !found {
		return trimmed
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(after), "```"))
}

// EncodeResponse writes the response contract document a client will parse.
// HTML escaping is off so the stored raw output stays readable, and the
// indentation is there for the same reason.
func EncodeResponse(w io.Writer, response Response) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(response)
}

// PRMetadata is the PR shape passed to a plugin via the --headers flag.
// RepoPath is the repository's local clone, at whatever commit it is on, and
// WorktreePath the PR's worktree, at its head; either is empty when the
// server has none (WorkspaceFor opens the better of them).
type PRMetadata struct {
	Number       int      `json:"number"`
	Title        string   `json:"title"`
	Author       string   `json:"author"`
	BaseRef      string   `json:"base_ref"`
	HeadRef      string   `json:"head_ref"`
	State        string   `json:"state"`
	Milestone    string   `json:"milestone"`
	Labels       []string `json:"labels"`
	Assignees    []string `json:"assignees"`
	Reviewers    []string `json:"reviewers"`
	Draft        bool     `json:"draft"`
	CIStatus     string   `json:"ci_status"`
	CIFailures   []string `json:"ci_failures"`
	Body         string   `json:"body"`
	URL          string   `json:"url"`
	RepoPath     string   `json:"repo_path"`
	WorktreePath string   `json:"worktree_path"`
}

// Context renders the PR title and description a prompt wants alongside the
// diff, as lines ending in a newline (empty when the PR has neither).
func (m PRMetadata) Context() string {
	var context string
	if m.Title != "" {
		context += "PR Title: " + m.Title + "\n"
	}
	if m.Body != "" {
		context += "PR Description: " + m.Body + "\n"
	}
	return ShowHidden(context)
}
