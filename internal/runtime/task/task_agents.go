package task

import (
	"path/filepath"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/norma/transcript"
)

// agentCache belongs to one engine. Every role for a task shares the same
// resources, and the cache lock serializes construction with eviction.
type agentCache struct {
	mu       sync.Mutex
	revision uint64
	tasks    map[string]*taskAgents

	models    Models
	registry  Registry
	engine    Engine
	store     db.TaskStore
	profiles  db.LLMStore
	dir       string
	proxy     interface{ Snapshot() (string, string) }
	options   component.AgentOptions
	assembler agent.ToolAssembler
	recorder  agent.FindingRecorder
	events    *explorationruntime.Publisher
}

type taskAgents struct {
	Goals   *agent.GoalAgent
	Planner *agent.Planner
	Worker  *agent.Worker
	Main    *agent.MainAgent
}

// modelsAvailable honors explicit role bindings even if the chain is exhausted.
// An exhausted chain must never fall back to the global provider.
func (e *agentCache) modelsAvailable(state LLMState, roles ...string) bool {
	models := e.models
	if len(roles) == 0 {
		return false
	}
	unboundReady := models.Ready()
	if len(state.ProfileIDs) > 0 {
		unboundReady = state.ActiveID != nil && models.ProfileAvailable(*state.ActiveID)
	}
	for _, key := range roles {
		if _, _, ok := models.AgentBindingProvider(key); !ok && !unboundReady {
			return false
		}
	}
	return true
}

func (e *agentCache) resolve(t Handle) (*agent.Planner, *agent.Worker) {
	if t == nil || !e.modelsAvailable(t.TaskLLMState(), "planner", "worker") {
		return nil, nil
	}
	agents := e.forTask(t.TaskID())
	return agents.Planner, agents.Worker
}

func (e *engine) MainAgent(t Handle) *agent.MainAgent {
	if t == nil || !e.agents.modelsAvailable(t.TaskLLMState(), "mainagent") {
		return nil
	}
	return e.agents.forTask(t.TaskID()).Main
}

func (e *agentCache) evict(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.tasks, id)
}

func (e *agentCache) forTask(id string) *taskAgents {
	e.mu.Lock()
	defer e.mu.Unlock()
	for {
		revision := e.models.AgentRevision()
		if e.revision != revision || e.tasks == nil {
			e.revision = revision
			e.tasks = make(map[string]*taskAgents)
		}
		if cached := e.tasks[id]; cached != nil {
			return cached
		}
		bundle := e.buildTaskAgents(id)
		// A reload may have raced with the store reads during construction.
		if revision == e.models.AgentRevision() {
			e.tasks[id] = bundle
			return bundle
		}
	}
}

type taskAgent interface {
	SetAgentOptions(component.AgentOptions)
	SetToolAssembler(agent.ToolAssembler)
	SetFindingRecorder(agent.FindingRecorder)
	SetCompactionWindowResolver(func() int)
	SetNonStreaming(func() bool)
	SetMaxTokens(func() int)
	SetNoaEnabled(func() bool)
	SetProxy(string, string)
	SetWebSearch(agent.WebSearchOpts)
}

func (e *agentCache) configureRole(a taskAgent, p *taskRouter, options dto.AgentRunOptions) {
	a.SetAgentOptions(e.options)
	a.SetToolAssembler(e.assembler)
	a.SetFindingRecorder(e.recorder)
	a.SetCompactionWindowResolver(p.CompactionWindow)
	a.SetNonStreaming(p.NonStreaming)
	a.SetMaxTokens(p.MaxTokens)
	a.SetNoaEnabled(e.options.NoaCompactionEnabled)
	a.SetProxy(e.proxy.Snapshot())
	a.SetWebSearch(agent.WebSearchOpts(options.WebSearch))
}

func (e *agentCache) buildTaskAgents(id string) *taskAgents {
	const model = "task-router"
	goals := &agent.GoalAgent{GoalProvider: e.router(id, "goals")}
	goals.SetAgentOptions(e.options)
	planner := e.router(id, "planner")
	worker := e.router(id, "worker")
	main := e.router(id, "mainagent")
	tx := transcript.NewStore(filepath.Join(e.dir, "transcripts"))

	wo := e.options.RoleOptions("worker")
	wk := agent.NewWorker(worker, model, e.dir, tx, worker.CompactionWindow(), wo.MaxTurns)
	e.configureRole(wk, worker, wo)
	wk.SetRunTimeout(time.Duration(wo.RunSeconds) * time.Second)
	wk.SetConstraintInject(e.options.InjectWorkerConstraints)

	po := e.options.RoleOptions("planner")
	pl := agent.NewPlanner(planner, model, e.dir, tx, planner.CompactionWindow(), po.MaxTurns)
	e.configureRole(pl, planner, po)
	pl.SetKillWork(e.engine.KillWork)
	pl.SetSteerWork(e.engine.SteerWork)
	pl.SetConstraintInject(e.options.InjectPlannerConstraints)
	// Cold-node compaction follows the same task chain as the planner.
	pl.SetCompactor(agent.NewCompactor(planner, model))

	mo := e.options.RoleOptions("mainagent")
	ma := agent.NewMainAgent(main, model, e.dir, tx, main.CompactionWindow(), mo.MaxTurns)
	e.configureRole(ma, main, mo)
	ma.SetSteerWork(e.engine.SteerWork)
	return &taskAgents{Goals: goals, Planner: pl, Worker: wk, Main: ma}
}
