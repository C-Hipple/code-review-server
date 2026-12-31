// Command validate_reviewers checks how well the review plugins' auto-approve
// ratings sort pull requests that were reviewed before. It runs the plugins on
// each one, and the auto-approve decision on their answers, and writes a report
// comparing the ratings with what the reviews had found (labels.json):
//
//	GEMINI_API_KEY=... go run ./cmd/validate_reviewers
//
// Everything runs as the server runs it, on the commit the first review looked
// at, in a checkout that knows nothing of what came after. Nothing is written
// to GitHub, to the clone or to the server's database.
//
// With --prs planted it runs them on problems put into the code on purpose
// (planted/), and says which they find.
//
// Every answer is kept under --out, so a second run asks only for what failed
// or changed. --dry-run shows what would run, and needs no API key.
//
// docs/review_plugins.md says how to read the report, and how to label the pull
// requests of another repository.
package main

import (
	"cmp"
	"context"
	"crs/ai"
	"crs/config"
	"crs/decisions"
	"crs/internal/pluginkit"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v74/github"
)

type options struct {
	clone, repo   string
	prs           string
	count         int
	labels        string
	plugins       string
	prompt        string
	out           string
	jobs          int
	dryRun, fresh bool
	// What decides the verdict, when it isn't what writes the reviews. A model
	// alone is one of the reviews' provider.
	verdictProvider, verdictModel string
	// planted holds the problems to plant, the built-in ones when nil.
	planted fs.FS
}

func main() {
	// The server logs each plugin's stderr as a warning; here it goes to a file.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))

	var opts options
	answers := backend{decider: ai.NewDecider, generator: ai.NewProvider}
	flag.StringVar(&opts.clone, "clone", ".", "a clone of the repository, which is only read")
	flag.StringVar(&opts.repo, "repo", "", "the repository, as owner/name (default: the clone's origin)")
	flag.StringVar(&opts.prs, "prs", "", "the pull requests: numbers separated by commas, \"labeled\" or \"recent\" (default: the labeled ones, if there are labels); "+
		"or \"planted\", for problems put into the code on purpose, or the names of some of those")
	flag.IntVar(&opts.count, "count", 12, "how many labeled or recent pull requests; 0 for every labeled one")
	flag.StringVar(&opts.labels, "labels", "", "a JSON file saying what the reviews found (default: the built-in one, for this repository)")
	flag.StringVar(&opts.plugins, "plugins", "security_check,correctness_review,architecture_review", "the plugins: names under cmd/, or paths of programs")
	flag.StringVar(&opts.prompt, "prompt", "", "guidance for the verdict, as a workflow's AutoApprovePrompt gives it")
	flag.StringVar(&answers.provider, "provider", cmp.Or(os.Getenv(pluginkit.ProviderEnv), pluginkit.ProviderGemini), "gemini or openrouter")
	flag.StringVar(&answers.model, "model", os.Getenv(pluginkit.ModelEnv), "the model that writes the reviews, as the provider names it (default: gemini-flash-latest; openrouter has none)")
	flag.StringVar(&opts.verdictProvider, "verdict-provider", "", "what decides the verdict, if not what writes the reviews: gemini or openrouter")
	flag.StringVar(&opts.verdictModel, "verdict-model", "", "its model, for openrouter")
	flag.StringVar(&opts.out, "out", "", "where the answers and the report go (default: ~/.crs/validation/<owner>-<name>)")
	flag.IntVar(&opts.jobs, "jobs", 2, "how many pull requests to work on at once")
	flag.BoolVar(&opts.dryRun, "dry-run", false, "show what would run, and stop")
	flag.BoolVar(&opts.fresh, "fresh", false, "forget the answers kept about these pull requests, and ask again")
	flag.Parse()

	client := github.NewClient(&http.Client{Timeout: 30 * time.Second})
	if token := os.Getenv("CRS_GITHUB_TOKEN"); token != "" {
		client = client.WithAuthToken(token)
	}
	if err := validate(context.Background(), opts, client, answers, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// validate does it all: it prints a summary to stdout and its progress to
// stderr, and fails when any of the answers is missing.
func validate(ctx context.Context, opts options, client *github.Client, answers backend, stdout, stderr io.Writer) error {
	repo, err := openRepository(ctx, opts.clone, opts.repo)
	if err != nil {
		return err
	}
	repo.github = client
	labels, err := loadLabels(opts.labels, repo.String())
	if err != nil {
		return err
	}
	if opts.planted == nil {
		opts.planted = builtinPlanted
	}
	planted, err := loadPlanted(opts.planted, "planted")
	if err != nil {
		return err
	}
	problems, err := planted.chosen(opts.prs, repo.String())
	if err != nil {
		return err
	}
	if opts.out == "" {
		home, err := config.GetCRSHome()
		if err != nil {
			return err
		}
		opts.out = filepath.Join(home, "validation", repo.owner+"-"+repo.name)
	}
	if opts.out, err = filepath.Abs(opts.out); err != nil {
		return err
	}
	if err := os.MkdirAll(opts.out, 0o755); err != nil {
		return err
	}

	r := runner{
		backend:   answers,
		decision:  answers,
		results:   filepath.Join(opts.out, "results"),
		checkouts: filepath.Join(opts.out, "checkouts"),
	}
	if opts.verdictProvider != "" || opts.verdictModel != "" {
		r.decision.provider, r.decision.model = cmp.Or(opts.verdictProvider, answers.provider), opts.verdictModel
	}
	if r.decision.provider == decisions.ProviderGemini {
		// It decides with a model made for that, whichever one writes.
		r.decision.model = decisions.GeminiDefaultModel
	}
	if opts.prompt != "" {
		r.prompts = []string{opts.prompt}
	}
	if r.plugins, err = preparePlugins(ctx, splitList(opts.plugins), filepath.Join(opts.out, "bin")); err != nil {
		return err
	}

	var numbers []int
	if len(problems) > 0 {
		fmt.Fprintf(stderr, "Planting %s in %s\n", count(len(problems), "problem"), repo)
	} else {
		if numbers, err = choose(ctx, opts, labels, repo); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "Reading %s of %s\n", count(len(numbers), "pull request"), repo)
	}
	if err := repo.copyTo(ctx, filepath.Join(opts.out, "repo.git")); err != nil {
		return err
	}
	r.repo = repo
	var judgments []judgment
	for i := range problems {
		pr, err := repo.plant(ctx, planted, problems[i])
		if err != nil {
			return fmt.Errorf("planting %s: %w", problems[i].Name, err)
		}
		judgments = append(judgments, judgment{pr: pr, problem: &problems[i]})
	}
	for _, number := range numbers {
		j := judgment{label: labels.pr(number)}
		head := ""
		if j.label != nil {
			head = j.label.Head
		}
		file := filepath.Join(opts.out, "prs", fmt.Sprintf("%d-%s.json", number, cmp.Or(head, "first-review")))
		if opts.fresh {
			if err := os.RemoveAll(file); err != nil {
				return err
			}
		}
		j.pr, err = remember(file, func() (pullRequest, error) { return repo.pullRequest(ctx, number, head) })
		if err != nil {
			return fmt.Errorf("reading #%d: %w", number, err)
		}
		judgments = append(judgments, j)
	}
	if opts.fresh {
		for _, j := range judgments {
			if err := os.RemoveAll(filepath.Join(r.results, j.pr.id())); err != nil {
				return err
			}
		}
	}

	missing := r.missing(judgments)
	if opts.dryRun {
		printPlan(stdout, r, judgments, missing)
		return nil
	}
	if missing > 0 {
		// Both, so that the reviews aren't made for a verdict nobody can give.
		if err := cmp.Or(answers.ready(), r.decision.ready()); err != nil {
			return fmt.Errorf("%w (--dry-run shows what would run without it)", err)
		}
		fmt.Fprintf(stderr, "Making %s, %d at a time\n", count(missing, "plugin run"), opts.jobs)
	}
	r.judgeAll(ctx, judgments, opts.jobs, stderr)

	var report interface {
		summary() string
		full(dir string) string
		failures() []string
	} = newReport(r, labels, judgments)
	path := filepath.Join(opts.out, "report.md")
	if len(problems) > 0 {
		report = newPlantedReport(r, planted, judgments)
		path = filepath.Join(opts.out, "planted.md")
	}
	if err := writeFile(path, report.full(opts.out)); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s\nThe report is in %s\n", report.summary(), path)
	if failed := report.failures(); len(failed) > 0 {
		return fmt.Errorf("%s missing; running this again asks for those alone", count(len(failed), "answer"))
	}
	return nil
}

// choose picks the pull requests to run on.
func choose(ctx context.Context, opts options, labels labelFile, repo repository) ([]int, error) {
	which := opts.prs
	if which == "" {
		if which = "recent"; len(labels.PRs) > 0 {
			which = "labeled"
		}
	}
	var numbers []int
	switch which {
	case "labeled":
		if len(labels.PRs) == 0 {
			return nil, fmt.Errorf("there are no labels for %s: name a file with --labels", repo)
		}
		for _, pr := range labels.PRs {
			numbers = append(numbers, pr.Number)
		}
		if opts.count > 0 && opts.count < len(numbers) {
			numbers = numbers[:opts.count]
		}
	case "recent":
		if opts.count < 1 {
			return nil, errors.New("--count says how many recent pull requests to take")
		}
		return repo.recent(ctx, opts.count)
	default:
		for _, s := range splitList(which) {
			n, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
			if err != nil || n < 1 {
				return nil, fmt.Errorf("--prs: %q is not a pull request's number, \"labeled\", \"recent\" or \"planted\"", s)
			}
			if !slices.Contains(numbers, n) {
				numbers = append(numbers, n)
			}
		}
	}
	return numbers, nil
}

// missing is how many plugin runs there is no answer of yet.
func (r runner) missing(judgments []judgment) int {
	n := 0
	for _, j := range judgments {
		for _, p := range r.plugins {
			if !r.answered(p, j.pr) {
				n++
			}
		}
	}
	return n
}

func printPlan(w io.Writer, r runner, judgments []judgment, missing int) {
	bytes, width := 0, 6
	for _, j := range judgments {
		width = max(width, len(j.pr.String()))
	}
	for _, j := range judgments {
		fmt.Fprintf(w, "%-*s %s  %3d files  %+6d %+6d  %4d KB  %s\n", width, j.pr,
			j.pr.Head[:min(len(j.pr.Head), 8)], j.pr.Files, j.pr.Additions, -j.pr.Deletions, len(j.pr.Diff)/1000, j.pr.Title)
		bytes += len(j.pr.Diff)
	}
	verdicts := "a verdict for each pull request"
	if r.decision.String() != r.backend.String() {
		verdicts += " with " + r.decision.String()
	}
	fmt.Fprintf(w, "\n%s to make with %s, %d kept from before, and %s.\n",
		count(missing, "plugin run"), r.backend, len(judgments)*len(r.plugins)-missing, verdicts)
	fmt.Fprintf(w, "The diffs come to %d KB. A review is a conversation of several dozen turns and each sends its diff again, "+
		"so expect to send many times that.\n", bytes/1000)
}

// judgeAll has the plugins and then the decision look at every pull request,
// as many at a time as jobs says, saying on progress how it goes.
func (r runner) judgeAll(ctx context.Context, judgments []judgment, jobs int, progress io.Writer) {
	var wg sync.WaitGroup
	var printing sync.Mutex
	slots := make(chan struct{}, max(jobs, 1))
	for i := range judgments {
		j := &judgments[i]
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			r.judge(ctx, j, func(format string, args ...any) {
				printing.Lock()
				defer printing.Unlock()
				fmt.Fprintf(progress, "%s "+format+"\n", append([]any{j.pr}, args...)...)
			})
		})
	}
	wg.Wait()
}

func splitList(s string) []string {
	var items []string
	for item := range strings.SplitSeq(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	return items
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
