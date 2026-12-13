package dto

// TriggerFire is one assembled trigger event handed to the trigger component.
// The scheduler owns condition evaluation and message assembly; the queue
// runtime is unaware of these business fields.
type TriggerFire struct {
	AgentKey  string
	Title     string
	Message   string
	TaskID    int64
	TaskDesc  string
	TaskGoal  string
	Mergeable bool
}
