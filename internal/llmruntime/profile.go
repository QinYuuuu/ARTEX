package llmruntime

// ProfileAvailable checks whether a persisted profile can supply a provider,
// reusing the runtime's provider cache without exposing clients to callers.
func (r *Runtime) ProfileAvailable(id int64) bool {
	_, _, ok := r.ProviderForProfile(id)
	return ok
}
