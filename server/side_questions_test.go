package server

import (
	"context"
	"iter"
	"strconv"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/Autumn-27/artex/sidequestion"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/require"
)

type sideRuntimeProvider struct {
	started chan llm.CompletionRequest
	release chan struct{}
}

func (p *sideRuntimeProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(y func(llm.StreamEvent, error) bool) {
		p.started <- req
		if !y(llm.StreamEvent{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 19}}, nil) {
			return
		}
		if !y(llm.StreamEvent{Type: llm.SETextDelta, Text: "partial answer"}, nil) {
			return
		}
		select {
		case <-p.release:
			y(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
		case <-ctx.Done():
			y(llm.StreamEvent{}, ctx.Err())
		}
	}
}
func (p *sideRuntimeProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	for _, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("atomic answer")}}, "end_turn", llm.Usage{InputTokens: 19}, nil
}

type sideRuntimeFixture struct {
	s        *Server
	m        *Manager
	provider *sideRuntimeProvider
}

func newSideRuntimeFixture(t *testing.T) *sideRuntimeFixture {
	t.Helper()
	m, err := newTestManager(t, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{m: m, engine: NewEngine(m), ctx: ctx, jwtKey: []byte("btw-test-signing-key-only"), chatBusy: map[string]bool{}}
	s.initSideQuestions()
	p := &sideRuntimeProvider{started: make(chan llm.CompletionRequest, 16), release: make(chan struct{})}
	cfg := dto.ModelConfig{Format: llm.FormatOpenAI, BaseURL: "http://fixture.invalid", Model: "fixture", Stream: true}
	s.cfgMu.Lock()
	s.llmCfg = cfg
	s.llmOn = true
	s.llmDirect = sidequestion.BindConfig(p, cfg, 0, "fixture")
	s.cfgMu.Unlock()
	f := &sideRuntimeFixture{s: s, m: m, provider: p}
	t.Cleanup(func() {
		cancel()
		for _, done := range s.cancelSideWhere(func(sidequestion.Parent) bool { return true }) {
			<-done
		}
		<-s.side.done
		s.flushSideSnapshots()
		m.Close()
	})
	return f
}
func TestSideRejectsDeletedOrChangedCachedProfile(t *testing.T) {
	f := newSideRuntimeFixture(t)
	p := &db.LLMProfile{Name: "btw-cached-profile", Format: "openai", BaseURL: "http://fixture.invalid", APIKey: "test-only", Model: "fixture", Streaming: true}
	id, err := f.m.pg.SaveProfile(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.m.pg.DeleteProfile(id) })
	cfg, ok := f.s.modelRuntime().LoadProfileConfig(id)
	if !ok {
		t.Fatal("profile unavailable")
	}
	f.s.models = &fixtureModels{modelRuntime: f.s.modelRuntime(), id: id, provider: f.provider, cfg: cfg}
	model := sidequestion.ModelForConfig(cfg, id, p.Name)
	if _, err = f.s.sideProvider(model); err != nil {
		t.Fatal(err)
	}
	if _, err = f.m.pg.Exec(`UPDATE llm_profiles SET model='changed' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.sideProvider(model); err == nil {
		t.Fatal("cached profile bypassed model identity check")
	}
	if err = f.m.pg.DeleteProfile(id); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.sideProvider(model); err == nil {
		t.Fatal("deleted profile remained usable from cache")
	}
}

func TestSideTaskDrainWaitsForFinalPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	done := make(chan struct{})
	m := &Manager{}
	s := &Server{m: m, engine: NewEngine(m), ctx: ctx,
		side: &sideQuestionState{runs: sideruntime.New(ctx, &m.users)}}
	parent, finish, admitted := s.side.runs.Begin()
	require.True(t, admitted)
	unlock := s.side.runs.LockCommands()
	s.side.runs.Start(parent, time.Second*3, "request", sidequestion.Parent{TaskID: 42}, finish, func(ctx context.Context, _ context.CancelFunc) {
		<-ctx.Done()
		cancelRun()
		<-done
	})
	unlock()
	require.True(t, s.beginTaskDelete("42"))
	result := make(chan error, 1)
	go func() { result <- s.taskArchiveRuntime().DrainArchive(ctx, "42") }()
	select {
	case <-runCtx.Done():
		require.NoError(t, ctx.Err())
	case <-ctx.Done():
		t.Fatal("archive did not cancel side request")
	}
	require.True(t, s.engine.IsDeleting("42"))
	select {
	case err := <-result:
		t.Fatalf("drain returned before persistence: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(done)
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("drain did not finish")
	}
	s.abortTaskDelete("42")
	require.False(t, s.engine.IsDeleting("42"))
}

func TestSideRestoredWorkerRuntimePublishesNewCheckpoint(t *testing.T) {
	f := newSideRuntimeFixture(t)
	task, err := createTestTask(f.m, "restore side publisher", "context", nil, 3600, 0)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() { _, _ = f.m.taskStore.DeleteTaskCascadePrepared(id, false, false, false, nil) })
	if err := f.m.taskStore.SetPaused(id, true); err != nil {
		t.Fatal(err)
	}
	iid, err := task.Store.AddNode(db.KindIntent, map[string]any{"summary": "restored worker"}, 1, "paused", "planner", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the production startup path, including the deadline coordinator
	// which registers the shared runtime before the worker loops.
	f.s.restoreTaskRuntimes()
	t.Cleanup(func() {
		for _, task := range f.m.List() {
			f.s.engine.StopTask(task.ID)
		}
	})
	f.s.engine.runtimeMu.Lock()
	runtime := f.s.engine.runtimes[task.ID]
	f.s.engine.runtimeMu.Unlock()
	if runtime == nil {
		t.Fatal("restored task runtime missing")
	}
	p := sidequestion.Parent{TaskID: id, ExplorationID: task.ExpID, IntentID: iid}
	close(f.provider.release)
	bound := sidequestion.BindConfig(f.provider, f.s.llmCfg, 0, "fixture")
	ctx, deps := sidequestion.Attach(runtime.ctx, p, harness.QueryDeps{}, bound)
	_, _, _, err = deps.CallModelSync(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("after restart context")}})
	if err != nil {
		t.Fatal(err)
	}
	f.s.flushSideSnapshots()
	snap, err := f.m.pg.SideSnapshot(t.Context(), p.Key())
	if err != nil || snap == nil || snap.Request.Messages[0].Text() != "after restart context" {
		t.Fatalf("restored runtime lost checkpoint publisher: %+v %v", snap, err)
	}
}

// Replace only model resolution; the production runtime remains responsible for
// all other model state and is closed by the fixture owner.
type fixtureModels struct {
	modelRuntime
	id       int64
	provider llm.Provider
	cfg      dto.ModelConfig
}

func (f *fixtureModels) ProviderForProfile(id int64) (llm.Provider, dto.ModelConfig, bool) {
	if id == f.id {
		return f.provider, f.cfg, true
	}
	return f.modelRuntime.ProviderForProfile(id)
}
