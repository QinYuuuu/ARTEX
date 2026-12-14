package server

// Notification state belongs to the runtime; Task only adapts taskruntime.Handle.
func (t *Task) Notify() { t.state.Notify() }

func (t *Task) NotifyGoal(texts []string) { t.state.NotifyGoal(texts) }

func (t *Task) NotifyGoalDeleted(text string) { t.state.NotifyGoalDeleted(text) }

func (t *Task) NotifyGoalEdited(oldText, newText string) {
	t.state.NotifyGoalEdited(oldText, newText)
}

func (t *Task) NotifyCancelled(intentID int64, summary, reason string) {
	t.state.NotifyCancelled(intentID, summary, reason)
}
