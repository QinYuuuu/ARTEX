package task

type TaskInfo struct {
	ID, Description, Goal string
	ExplorationID         int64
}

type EngineState struct {
	LastActivity int64
	Paused       bool
	ActiveCalls  int64
	Ready        bool
	Started      bool
}

// Observation stays bound to the same task while statistics are being read.
type Observation interface {
	Info() TaskInfo
	Ready() bool
	State() EngineState
}

type observation struct {
	task   Handle
	engine EngineReader
}

func (q *Queries) Ready() bool { return q.engine != nil && q.engine.Ready() }

func (q *Queries) ResolveTask(id string) (Observation, bool) {
	task := q.registry.Resolve(id)
	if task == nil {
		return nil, false
	}
	return observation{task: task, engine: q.engine}, true
}

func (o observation) Info() TaskInfo {
	source := o.task.ReportSource()
	return TaskInfo{ID: o.task.TaskID(), Description: source.Description, Goal: source.Goal, ExplorationID: source.ExplorationID}
}

func (o observation) Ready() bool {
	return o.engine != nil && o.engine.ReadyForTask(o.task)
}

func (o observation) State() EngineState {
	if o.engine == nil {
		return EngineState{}
	}
	id := o.task.TaskID()
	return EngineState{
		LastActivity: o.engine.LastActivity(id),
		Paused:       o.engine.IsPaused(id),
		ActiveCalls:  o.engine.ActiveLLMCalls(id),
		Ready:        o.Ready(),
		Started:      o.engine.Started(id),
	}
}
