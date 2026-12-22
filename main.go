package main

import (
	"crs/ai"
	"crs/config"
	"crs/forge"
	"crs/git_tools"
	"crs/logger"
	"crs/server"
	"crs/workflows"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
)

func main() {
	oneOff := flag.Bool("oneoff", false, "Pass oneoff to only run once")
	serverFlag := flag.Bool("server", false, "Run as an RPC server")
	testFlag := flag.Bool("test", false, "Run in test mode")
	listPRs := flag.Bool("list-prs", false, "List all PRs from the database")
	listSections := flag.Bool("list-sections", false, "List all sections from the database")
	getPRFlag := flag.String("pr", "", "Get cached details for a specific PR (format: owner/repo/number, or its URL)")
	localComments := flag.Bool("local-comments", false, "Print the comments, replies and review summaries written locally and not on GitHub, for every PR or just the one -pr names")
	jsonFlag := flag.Bool("json", false, "With -local-comments, print JSON")
	printDefaultConfig := flag.Bool("print-default-config", false, "Print the built-in default configuration and exit")
	flag.Parse()

	// What -local-comments prints is read by agents, whose shells hand them
	// stderr along with stdout: keep the log to what went wrong.
	if *localComments && os.Getenv(logger.LogLevelEnv) == "" {
		os.Setenv(logger.LogLevelEnv, "warn")
	}
	log := logger.New()
	slog.SetDefault(log)
	slog.Info("starting")

	// Printing the defaults is what someone does before they have a config, a
	// database, or a token, so it happens before anything is initialized.
	if *printDefaultConfig {
		fmt.Print(config.DefaultConfigTOML)
		return
	}

	if *localComments && flag.NArg() > 0 {
		// Left alone, a PR given without -pr would print every PR's comments.
		fmt.Fprintf(os.Stderr, "error: unexpected argument %q; name a PR with -pr\n", flag.Arg(0))
		os.Exit(2)
	}
	flag.Visit(func(f *flag.Flag) {
		// So would -pr "$(gh pr view ...)" when that command fails.
		if *localComments && f.Name == "pr" && strings.TrimSpace(*getPRFlag) == "" {
			fmt.Fprintln(os.Stderr, "error: -pr is empty; expected owner/repo/number")
			os.Exit(2)
		}
	})
	if *jsonFlag && !*localComments {
		fmt.Fprintln(os.Stderr, "error: -json only goes with -local-comments")
		os.Exit(2)
	}

	// Lets a config that never names a GithubUsername still know who "me" is.
	// Set before Initialize so the very first parse can use it. It asks
	// GitHub, which -local-comments never does.
	if !*localComments {
		config.LoginResolver = git_tools.GetAuthenticatedLogin
	}

	// Initialize configuration
	if err := config.Initialize(); err != nil {
		slog.Error("Failed to initialize configuration", "error", err)
		os.Exit(1)
	}
	defer config.C().DB.Close()

	if *testFlag {
		content, err := server.GetFullPRResponse("C-Hipple", "gtdbot", 9, false, nil)
		if err != nil {
			slog.Error("Error getting PR response", "error", err)
			os.Exit(1)
		}
		fmt.Println(content)
		return
	}

	if *listPRs {
		if err := runListPRs(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *listSections {
		if err := runListSections(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *localComments {
		if err := runLocalComments(os.Stdout, *getPRFlag, *jsonFlag); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *getPRFlag != "" {
		if err := runGetPR(*getPRFlag); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *oneOff && *serverFlag {
		slog.Error("Cannot run in both server and oneoff mode")
		os.Exit(1)
	}

	cfg := config.C()
	logConfigProblems(&cfg)
	workflows_list := workflows.MatchWorkflows(cfg.RawWorkflows, &cfg.Repos, cfg.JiraDomain)
	ms := workflows.NewManagerService(
		workflows_list,
		*oneOff,
		cfg.SleepDuration,
	)
	ms.Initialize()

	// Rank the sections a workflow's RankPrompt asks for once each cycle has
	// written them. It runs before the next cycle starts (and before a
	// --oneoff run exits), so it suits either mode.
	workflows.SetCycleEndHook(server.RankSections)

	if *serverFlag {
		// Compute plugin results and the automatic AI features off the back of
		// the workflow cycle that added or refreshed a PR, so opening a review
		// finds them already cached. Only registered in server mode: a
		// workflow-only process exits when its cycle ends and would kill the
		// hooks mid-run.
		workflows.SetPRUpdatedHook(server.WarmPRAnalysis)
		// Run the plugins a section always runs (AlwaysRunPlugins) for each
		// PR a workflow writes into it.
		workflows.SetSectionPluginsHook(server.RunSectionPlugins)
		// Tell a subscribed client — the web client's bridge — about each PR
		// a webhook delivery changes, so a page showing it can refresh.
		workflows.SetPRChangedHook(server.NotifyPRChanged)
		// Rank as above, then tell a subscribed client when the cycle changed
		// the review list (Server.ReviewsChanged).
		workflows.SetCycleEndHook(server.CycleEnded)

		go func() {
			slog.Info("Starting pprof server", "addr", "localhost:6061")
			if err := http.ListenAndServe("localhost:6061", nil); err != nil {
				slog.Error("pprof server exited", "error", err)
			}
		}()
		go ms.Run()
		server.RunServer()
	} else {
		ms.Run()
	}
}

// logConfigProblems runs the same validation the config-editing RPCs use and
// logs whatever it finds. The config file is loaded, not rejected: a config that
// was written by hand has never been validated before now, and most problems
// only affect one workflow. They are logged as errors because the visible
// symptom — a section that is simply empty — otherwise gives no hint that
// anything is wrong.
func logConfigProblems(cfg *config.Config) {
	problems := append(config.Validate(cfg), workflows.ValidateWorkflows(cfg.RawWorkflows, cfg.Repos)...)
	problems = append(problems, workflows.ValidateRepoForges(cfg)...)
	problems = append(problems, ai.ValidateFeatures(cfg.AIFeatures)...)
	if len(problems) == 0 {
		return
	}
	slog.Error("Configuration problems found; affected workflows may not behave as configured", "count", len(problems))
	for _, p := range problems {
		if p.Workflow >= 0 && p.Workflow < len(cfg.RawWorkflows) {
			slog.Error("Config problem", "workflow", cfg.RawWorkflows[p.Workflow].Name, "field", p.Field, "problem", p.Message)
			continue
		}
		slog.Error("Config problem", "field", p.Field, "problem", p.Message)
	}
}

func runListPRs() error {
	renderer := server.NewOrgRenderer(config.C().DB)
	items, err := renderer.GetAllReviewItems()
	if err != nil {
		return err
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SECTION\tSTATUS\tREPO\t#\tAUTHOR\tTITLE")
	for _, item := range items {
		fmt.Fprintf(w, "%s\t%s\t%s/%s\t%d\t%s\t%s\n",
			item.Section, item.Status, item.Owner, item.Repo,
			item.Number, item.Author, item.Title)
	}
	return w.Flush()
}

func runListSections() error {
	db := config.C().DB
	sections, err := db.GetAllSections()
	if err != nil {
		return err
	}

	allItems, err := db.GetAllItems()
	if err != nil {
		return err
	}

	countBySection := make(map[int64]int)
	for _, item := range allItems {
		countBySection[item.SectionID]++
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SECTION\tPRIORITY\tITEMS")
	for _, section := range sections {
		fmt.Fprintf(w, "%s\t%d\t%d\n", section.SectionName, section.Priority, countBySection[section.ID])
	}
	return w.Flush()
}

// parsePRArg reads the PR a flag names: owner/repo/number, owner/repo#number,
// or its URL, as `gh pr create` prints it.
func parsePRArg(prArg string) (forge.PRRef, error) {
	path := strings.TrimSpace(prArg)
	if u, err := url.Parse(path); err == nil && u.Host != "" {
		path = strings.Replace(strings.TrimPrefix(u.Path, "/"), "/pull/", "/", 1)
		// The tab a browser was on: .../pull/123/files.
		if parts := strings.Split(path, "/"); len(parts) > 3 {
			path = strings.Join(parts[:3], "/")
		}
	}
	parts := strings.Split(strings.Replace(path, "#", "/", 1), "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return forge.PRRef{}, fmt.Errorf("invalid PR format %q, expected owner/repo/number", prArg)
	}
	number, err := strconv.Atoi(parts[2])
	if err != nil {
		return forge.PRRef{}, fmt.Errorf("invalid PR number %q: %w", parts[2], err)
	}
	return forge.PRRef{Owner: parts[0], Repo: parts[1], Number: number}, nil
}

func runGetPR(prArg string) error {
	pr, err := parsePRArg(prArg)
	if err != nil {
		return err
	}

	details, err := server.GetPRDetails(pr.Owner, pr.Repo, pr.Number, false)
	if err != nil {
		return err
	}
	content, err := server.GetFullPRResponse(pr.Owner, pr.Repo, pr.Number, false, details)
	if err != nil {
		return err
	}
	fmt.Println(content)
	return nil
}

func runLocalComments(w io.Writer, prArg string, asJSON bool) error {
	var only *forge.PRRef
	if prArg != "" {
		pr, err := parsePRArg(prArg)
		if err != nil {
			return err
		}
		only = &pr
	}
	reviews, err := server.LocalReviews(only)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(reviews)
	}
	if len(reviews) == 0 {
		where := "any PR"
		if only != nil {
			where = only.String()
		}
		_, err := fmt.Fprintf(w, "No local comments on %s.\n", where)
		return err
	}
	return server.WriteLocalReviews(w, reviews)
}
