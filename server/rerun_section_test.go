package server

import (
	"context"
	"crs/config"
	"crs/database"
	"crs/decisions"
	"crs/workflows"
	"errors"
	"path/filepath"
	"testing"
)

type stubDecisionsClient struct {
	calls int
}

func (c *stubDecisionsClient) Provider() string { return decisions.ProviderGemini }
func (c *stubDecisionsClient) Model() string    { return "stub-decision" }
func (c *stubDecisionsClient) Decide(_ context.Context, req decisions.Request) (*decisions.Response, error) {
	c.calls++
	answers := make(map[string]decisions.Answer, len(req.Questions))
	for key, q := range req.Questions {
		answers[key] = decisions.Answer{
			Type:       q.Type,
			Score:      2,
			Confidence: 0.9,
		}
	}
	return &decisions.Response{Answers: answers}, nil
}

func TestRerunSectionRPC(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	// Seed two ranked sections; only Alpha should be ranked by RerunSection("Alpha").
	alpha, err := db.GetOrCreateSection("Alpha", 1)
	if err != nil {
		t.Fatalf("GetOrCreateSection Alpha: %v", err)
	}
	beta, err := db.GetOrCreateSection("Beta", 2)
	if err != nil {
		t.Fatalf("GetOrCreateSection Beta: %v", err)
	}
	if _, err := db.UpsertItemWithWorkflow(alpha.ID, "acme/widgets-1", "TODO", "First", []string{"1", "Repo: acme/widgets", "https://github.com/acme/widgets/pull/1"}, nil, 0, "alpha_wf"); err != nil {
		t.Fatalf("UpsertItemWithWorkflow alpha: %v", err)
	}
	if _, err := db.UpsertItemWithWorkflow(beta.ID, "acme/other-2", "TODO", "Second", []string{"2", "Repo: acme/other", "https://github.com/acme/other/pull/2"}, nil, 0, "beta_wf"); err != nil {
		t.Fatalf("UpsertItemWithWorkflow beta: %v", err)
	}

	config.SetC(config.Config{
		DB: db,
		RawWorkflows: []config.RawWorkflow{
			{Name: "alpha_wf", SectionTitle: "Alpha", RankPrompt: "urgent first"},
			{Name: "beta_wf", SectionTitle: "Beta", RankPrompt: "urgent first"},
		},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	reloaded := false
	oldReload := reloadConfigForRerun
	reloadConfigForRerun = func() error {
		reloaded = true
		return nil
	}
	t.Cleanup(func() { reloadConfigForRerun = oldReload })

	var ranSection string
	oldRun := runSectionWorkflows
	runSectionWorkflows = func(section string) (workflows.SectionRunResult, error) {
		ranSection = section
		return workflows.SectionRunResult{
			Section:      section,
			WorkflowsRun: 2,
			Added:        1,
			Updated:      3,
			Deleted:      1,
			Skipped:      4,
		}, nil
	}
	t.Cleanup(func() { runSectionWorkflows = oldRun })

	stub := &stubDecisionsClient{}
	oldClient := newRankingClient
	newRankingClient = func(cfg config.Config) (decisions.Client, error) {
		return stub, nil
	}
	t.Cleanup(func() { newRankingClient = oldClient })

	h := &RPCHandler{}
	var reply RerunSectionReply
	if err := h.RerunSection(&RerunSectionArgs{Section: "  Alpha  "}, &reply); err != nil {
		t.Fatalf("RerunSection error: %v", err)
	}

	if !reloaded {
		t.Error("expected config reload before section rerun")
	}
	if ranSection != "Alpha" {
		t.Errorf("ranSection = %q, want %q", ranSection, "Alpha")
	}
	if !reply.Okay || reply.Section != "Alpha" || reply.WorkflowsRun != 2 ||
		reply.Added != 1 || reply.Updated != 3 || reply.Deleted != 1 || reply.Skipped != 4 {
		t.Errorf("unexpected reply: %+v", reply)
	}
	// Only Alpha should have been ranked, not Beta.
	if stub.calls != 1 {
		t.Errorf("expected exactly 1 ranking call (Alpha only), got %d", stub.calls)
	}
	if _, ok, _ := db.GetSectionRanking("Alpha"); !ok {
		t.Error("expected Alpha ranking to be stored")
	}
	if _, ok, _ := db.GetSectionRanking("Beta"); ok {
		t.Error("expected Beta ranking to remain untouched")
	}
}

func TestRerunSectionRPCValidationAndErrors(t *testing.T) {
	oldReload := reloadConfigForRerun
	reloadConfigForRerun = func() error { return nil }
	t.Cleanup(func() { reloadConfigForRerun = oldReload })

	oldRun := runSectionWorkflows
	runSectionWorkflows = func(section string) (workflows.SectionRunResult, error) {
		return workflows.SectionRunResult{}, errors.New("boom")
	}
	t.Cleanup(func() { runSectionWorkflows = oldRun })

	h := &RPCHandler{}
	var reply RerunSectionReply
	if err := h.RerunSection(&RerunSectionArgs{Section: "   "}, &reply); err == nil {
		t.Error("expected error for blank section")
	}
	if err := h.RerunSection(&RerunSectionArgs{Section: "Alpha"}, &reply); err == nil {
		t.Error("expected workflow error to propagate")
	}
	if reply.Okay {
		t.Error("expected reply.Okay to be false on error")
	}
}

func TestRerunSectionRPCPartialFailureStillRanksAndNotifies(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	alpha, err := db.GetOrCreateSection("Alpha", 1)
	if err != nil {
		t.Fatalf("GetOrCreateSection Alpha: %v", err)
	}
	if _, err := db.UpsertItemWithWorkflow(alpha.ID, "acme/widgets-1", "TODO", "First", []string{"1", "Repo: acme/widgets", "https://github.com/acme/widgets/pull/1"}, nil, 0, "alpha_wf"); err != nil {
		t.Fatalf("UpsertItemWithWorkflow alpha: %v", err)
	}

	config.SetC(config.Config{
		DB: db,
		RawWorkflows: []config.RawWorkflow{
			{Name: "alpha_wf", SectionTitle: "Alpha", RankPrompt: "urgent first"},
		},
	})
	t.Cleanup(func() { config.SetC(config.Config{}) })

	oldReload := reloadConfigForRerun
	reloadConfigForRerun = func() error { return nil }
	t.Cleanup(func() { reloadConfigForRerun = oldReload })

	oldRun := runSectionWorkflows
	runSectionWorkflows = func(section string) (workflows.SectionRunResult, error) {
		return workflows.SectionRunResult{
			Section:      section,
			WorkflowsRun: 1,
			Added:        1,
		}, errors.New("second workflow failed")
	}
	t.Cleanup(func() { runSectionWorkflows = oldRun })

	stub := &stubDecisionsClient{}
	oldClient := newRankingClient
	newRankingClient = func(cfg config.Config) (decisions.Client, error) {
		return stub, nil
	}
	t.Cleanup(func() { newRankingClient = oldClient })

	h := &RPCHandler{}
	var reply RerunSectionReply
	if err := h.RerunSection(&RerunSectionArgs{Section: "Alpha"}, &reply); err == nil {
		t.Fatal("expected partial failure error to be returned")
	}
	if stub.calls != 1 {
		t.Errorf("expected RankSection to still run after partial failure, got %d calls", stub.calls)
	}
}
