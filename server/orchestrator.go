package server

// Orchestrator owns the host-tool orchestration still hosted by the server:
// cross-task orchestration tools, platform administration tools, user-defined
// custom tool execution, finding evidence tools and their startup seeding. It
// borrows the runtime resources and delegates task control to TaskCoordinator.
type Orchestrator struct {
	*Runtime
	tasks *TaskCoordinator
}
