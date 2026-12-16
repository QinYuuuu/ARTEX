package dto

// TriggerFire carries a trigger event through queuing, merging and execution.
type TriggerFire struct {
	AgentKey  string
	Title     string
	Message   string
	TaskID    int64
	TaskDesc  string
	TaskGoal  string
	Mergeable bool
}

// TriggerBehavior is the agent's scheduling configuration at submission time.
type TriggerBehavior struct {
	RunMode     string // serial | parallel
	MergeMode   string // by_task | all | none (serial only)
	MaxParallel int    // per-agent parallel limit, <= 0 means unlimited
}

// TriggerBatch contains pending events for one agent and the behavior in
// effect when the queue reserved an execution slot.
type TriggerBatch struct {
	Events   []TriggerFire
	Behavior TriggerBehavior
}
