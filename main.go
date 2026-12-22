package main

import (
	"context"
	"crs/ai"
	"crs/config"
	"crs/database"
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
	"os"
	"strings"
	"text/tabwriter"
)

func main() {
	oneOff := flag.Bool("oneoff", false, "Pass oneoff to only run once")
	serverFlag := flag.Bool("server", false, "Run as an RPC server")
	mcpFlag := flag.Bool("mcp", false, "Serve the MCP tools on stdin and stdout, for an MCP client to start (needs [MCP] Enabled in the config)")
	testFlag := flag.Bool("test", false, "Run in test mode")
	listPRs := flag.Bool("list-prs", false, "List all PRs from the database")
	listSections := flag.Bool("list-sections", false, "List all sections from the database")
	getPRFlag := flag.String("pr", "", "Get cached details for a specific PR (format: owner/repo/number, or its URL)")
	localComments := flag.Bool("local-comments", false, "Print the comments, replies and review summaries written locally and not on GitHub, for every PR or just the one -pr names")
	addPR := flag.String("add-pr", "", "Put an open PR into the section -section names and process it at once (format: owner/repo/number, or its URL)")
	removePR := flag.String("remove-pr", "", "Take a PR that -add-pr put into the section -section names out again")
	sectionFlag := flag.String("section", "", "The section -add-pr or -remove-pr is about")
	jsonFlag := flag.Bool("json", false, "With -local-comments, print JSON")
	printDefaultConfig := flag.Bool("print-default-config", false, "Print the built-in default configuration and exit")
	flag.Parse()

	given := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { given[f.Name] = true })
	sectionPR := given["add-pr"] || given["remove-pr"]

	// What these print is read by agents, whose shells hand them stderr along
	// with stdout: keep the log to what went wrong.
	if (*localComments || sectionPR) && os.Getenv(logger.LogLevelEnv) == "" {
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
	// So would -pr "$(gh pr view ...)" when that command fails.
	if *localComments && given["pr"] && strings.TrimSpace(*getPRFlag) == "" {
		fmt.Fprintln(os.Stderr, "error: -pr is empty; expected owner/repo/number")
		os.Exit(2)
	}
	if sectionPR || given["section"] {
		if problem := sectionPRUsage(given, *addPR+*removePR, *sectionFlag, flag.Args()); problem != "" {
			fmt.Fprintf(os.Stderr, "error: %s\n", problem)
			os.Exit(2)
		}
	}
	if *jsonFlag && !*localComments {
		fmt.Fprintln(os.Stderr, "error: -json only goes with -local-comments")
		os.Exit(2)
	}

	if *mcpFlag {
		// What another flag prints isn't the protocol its client expects.
		if flag.NFlag() > 1 || flag.NArg() > 0 {
			fmt.Fprintln(os.Stderr, "error: -mcp takes no other flags or arguments")
			os.Exit(2)
		}
		if err := server.CheckMCPStdio(); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
	}

	// Lets a config that never names a GithubUsername still know who "me" is.
	// Set before Initialize so the very first parse can use it. It asks
	// GitHub, which -local-comments never does, and -add-pr leaves to the
	// server.
	if !*localComments && !sectionPR {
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

	if sectionPR {
		action := database.SectionPRAdd
		if given["remove-pr"] {
			action = database.SectionPRRemove
		}
		if err := server.RequestSectionPR(os.Stdout, action, *addPR+*removePR, *sectionFlag); err != nil {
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

	// Only the tools: the background sync is another process's, if anyone's.
	// The workflows, built above, say which forge each repository is on.
	if *mcpFlag {
		if err := server.RunMCPStdio(context.Background()); err != nil {
			slog.Error("The MCP server stopped", "error", err)
			os.Exit(1)
		}
		return
	}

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
		if !*oneOff {
			server.StartMCP()
		}
		ms.Run()
	}
}

// sectionPRUsage says what is wrong with how -add-pr, -remove-pr and -section
// were given, or nothing.
func sectionPRUsage(given map[string]bool, pr, section string, args []string) string {
	switch {
	case given["add-pr"] && given["remove-pr"]:
		return "-add-pr and -remove-pr don't go together"
	case !given["add-pr"] && !given["remove-pr"]:
		return "-section only goes with -add-pr and -remove-pr"
	case len(args) > 0:
		// Half of a section's name, most likely.
		return fmt.Sprintf("unexpected argument %q; quote a section name with spaces in it", args[0])
	case len(given) > 2 || len(given) == 2 && !given["section"]:
		return "-add-pr and -remove-pr take no other flag than -section"
	case strings.TrimSpace(pr) == "":
		return "no PR given; expected owner/repo/number"
	case strings.TrimSpace(section) == "":
		return "name the section with -section"
	}
	return ""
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

func runGetPR(prArg string) error {
	pr, err := forge.ParsePRRef(prArg)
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
		pr, err := forge.ParsePRRef(prArg)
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
		_, err := io.WriteString(w, server.NoLocalReviews(only))
		return err
	}
	return server.WriteLocalReviews(w, reviews)
}
