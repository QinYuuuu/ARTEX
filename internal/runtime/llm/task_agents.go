package llm

import (
	"path/filepath"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	explorationruntime "github.com/Autumn-27/artex/internal/runtime/exploration"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/transcript"
)

// ModelTasks exposes only the registry operations used by the model runtime.
type ModelTasks interface {
	NotifyActive()
	Resolve(string) taskruntime.Handle
	CommitTaskLLMState(string, taskruntime.LLMState) bool
}

// TaskExecution adds the resources required by task agents only. The
// configuration components borrow Execution without access to engine controls.
type TaskExecution struct {
	Execution
	Control  taskruntime.AgentControl
	Recorder agent.FindingRecorder
	Runs     *taskruntime.Runs
	Events   *explorationruntime.Publisher
}

type TaskAgents struct {
	Goals   *agent.GoalAgent
	Planner *agent.Planner
	Worker  *agent.Worker
	Main    *agent.MainAgent
}

// ResolveTaskAgents checks the current task chain before consulting the cache.
// A task with no usable profile must not fall back to the global provider.
// The pointer receiver lets startup bind this method before filling Execution.
func (e *TaskExecution) ResolveTaskAgents(t taskruntime.Handle) (*agent.Planner, *agent.Worker) {
	if t == nil || e.Runtime == nil || !e.TaskAvailable(t.TaskLLMState(), "planner", "worker") {
		return nil, nil
	}
	agents := e.AgentsForTask(t.TaskID())
	return agents.Planner, agents.Worker
}

// AgentsForTask serializes construction with eviction. Only the runtime owns
// the cache, including when multiple callers borrow the same execution view.
func (e TaskExecution) AgentsForTask(id string) *TaskAgents {
	e.taskMu.Lock()
	defer e.taskMu.Unlock()
	if cached := e.tasks[id]; cached != nil {
		return cached
	}
	bundle := e.buildTaskAgents(id)
	if e.tasks == nil {
		e.tasks = make(map[string]*TaskAgents)
	}
	e.tasks[id] = bundle
	return bundle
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

func (e TaskExecution) configureRole(a taskAgent, p *taskRouter, options dto.AgentRunOptions) {
	a.SetAgentOptions(e.Options)
	a.SetToolAssembler(e.Assembler)
	a.SetFindingRecorder(e.Recorder)
	a.SetCompactionWindowResolver(p.CompactionWindow)
	a.SetNonStreaming(p.NonStreaming)
	a.SetMaxTokens(p.MaxTokens)
	a.SetNoaEnabled(e.Options.NoaCompactionEnabled)
	a.SetProxy(e.Proxy.Snapshot())
	a.SetWebSearch(agent.WebSearchOpts(options.WebSearch))
}

func (e TaskExecution) buildTaskAgents(id string) *TaskAgents {
	const model = "task-router"
	goals := &agent.GoalAgent{GoalProvider: e.router(id, "goals")}
	goals.SetAgentOptions(e.Options)
	planner := e.router(id, "planner")
	worker := e.router(id, "worker")
	main := e.router(id, "mainagent")
	tx := transcript.NewStore(filepath.Join(e.Dir, "transcripts"))

	wo := e.Options.RoleOptions("worker")
	wk := agent.NewWorker(worker, model, e.Dir, tx, worker.CompactionWindow(), wo.MaxTurns)
	e.configureRole(wk, worker, wo)
	wk.SetRunTimeout(time.Duration(wo.RunSeconds) * time.Second)
	wk.SetConstraintInject(e.Options.InjectWorkerConstraints)

	po := e.Options.RoleOptions("planner")
	pl := agent.NewPlanner(planner, model, e.Dir, tx, planner.CompactionWindow(), po.MaxTurns)
	e.configureRole(pl, planner, po)
	pl.SetKillWork(e.Control.KillWork)
	pl.SetSteerWork(e.Control.SteerWork)
	pl.SetConstraintInject(e.Options.InjectPlannerConstraints)
	// Cold-node compaction follows the same task chain as the planner.
	pl.SetCompactor(agent.NewCompactor(planner, model))

	mo := e.Options.RoleOptions("mainagent")
	ma := agent.NewMainAgent(main, model, e.Dir, tx, main.CompactionWindow(), mo.MaxTurns)
	e.configureRole(ma, main, mo)
	ma.SetSteerWork(e.Control.SteerWork)
	return &TaskAgents{Goals: goals, Planner: pl, Worker: wk, Main: ma}
}
