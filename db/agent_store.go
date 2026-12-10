package db

// AgentStore owns Agent management persistence and borrows the initialized pool.
// Existing prompt-version and profile-binding transactions remain authoritative.
type AgentStore interface {
	ListAgents() ([]*Agent, error)
	GetAgentByKey(key string) (*Agent, error)
	AgentBindingCounts() (mcp map[int64]int, skill map[int64]int, tools map[string]int, err error)
	CreateAgent(key, name, description string) (*Agent, error)
	UpdateAgentMeta(key, name, description string) error
	DeleteAgent(key string) error
	SetAgentMaxTurns(key string, maxTurns int) error
	SetAgentLLMProfile(key string, id *int64) error
	SetAgentWebSearch(key string, on bool) error
	SetAgentInteractiveShell(key string, on bool) error
	SetAgentWrapupPrompt(key, prompt string) error
	SetAgentWrapupMaxTurns(key string, n int) error
	SetAgentTaskTimeoutWrapup(key, prompt string, maxTurns int) error
	SetAgentRunSeconds(key string, runSecs int) error
	SetAgentTriggerBehavior(key, runMode, mergeMode string, maxParallel int) error
	PromptVars(agentID int64) ([]PromptVar, error)
	CurrentPrompt(agentID int64) (string, error)
	SeedPromptIfEmpty(agentID int64, tmpl string) error
	ResetPromptToDefault(agentID int64, tmpl string) (int, error)
	SavePrompt(agentID int64, template, note, by string) (int, error)
	ListPromptVersions(agentID int64) ([]PromptVersion, error)
	AgentVisible(id int64, kind string) ([]int64, error)
	AgentSkillNames(id int64) ([]string, error)
	ListProfiles() ([]*LLMProfile, error)
	ProfileByID(id int64) (*LLMProfile, error)
	RemoveAgentFromToolBindings(agentKey string) error
	DeleteTriggersForAgent(agentKey string) error
	ListTriggersFor(agentKey string) ([]*AgentTrigger, error)
	CreateTrigger(t *AgentTrigger) (*AgentTrigger, error)
	UpdateTrigger(t *AgentTrigger) error
	DeleteTrigger(id int64) error
}

type agentStore struct{ db *DB }

var _ AgentStore = (*agentStore)(nil)

// NewAgentStore borrows the published shared connection without initializing it.
func NewAgentStore() AgentStore { return NewAgentStoreWithDB(GetDB()) }

// NewAgentStoreWithDB borrows a connection owned by the application lifecycle.
func NewAgentStoreWithDB(pg *DB) AgentStore {
	if pg == nil {
		return nil
	}
	return &agentStore{db: pg}
}

// Legacy runtime callers forward to the same implementation until they migrate.
func (d *DB) ListAgents() ([]*Agent, error) { return NewAgentStoreWithDB(d).ListAgents() }

func (d *DB) GetAgentByKey(key string) (*Agent, error) {
	return NewAgentStoreWithDB(d).GetAgentByKey(key)
}

func (d *DB) AgentBindingCounts() (mcp map[int64]int, skill map[int64]int, tools map[string]int, err error) {
	return NewAgentStoreWithDB(d).AgentBindingCounts()
}

func (d *DB) CreateAgent(key, name, description string) (*Agent, error) {
	return NewAgentStoreWithDB(d).CreateAgent(key, name, description)
}

func (d *DB) UpdateAgentMeta(key, name, description string) error {
	return NewAgentStoreWithDB(d).UpdateAgentMeta(key, name, description)
}

func (d *DB) DeleteAgent(key string) error { return NewAgentStoreWithDB(d).DeleteAgent(key) }

func (d *DB) SetAgentMaxTurns(key string, maxTurns int) error {
	return NewAgentStoreWithDB(d).SetAgentMaxTurns(key, maxTurns)
}

func (d *DB) SetAgentLLMProfile(key string, id *int64) error {
	return NewAgentStoreWithDB(d).SetAgentLLMProfile(key, id)
}

func (d *DB) SetAgentWebSearch(key string, on bool) error {
	return NewAgentStoreWithDB(d).SetAgentWebSearch(key, on)
}

func (d *DB) SetAgentInteractiveShell(key string, on bool) error {
	return NewAgentStoreWithDB(d).SetAgentInteractiveShell(key, on)
}

func (d *DB) SetAgentWrapupPrompt(key, prompt string) error {
	return NewAgentStoreWithDB(d).SetAgentWrapupPrompt(key, prompt)
}

func (d *DB) SetAgentWrapupMaxTurns(key string, n int) error {
	return NewAgentStoreWithDB(d).SetAgentWrapupMaxTurns(key, n)
}

func (d *DB) SetAgentTaskTimeoutWrapup(key, prompt string, maxTurns int) error {
	return NewAgentStoreWithDB(d).SetAgentTaskTimeoutWrapup(key, prompt, maxTurns)
}

func (d *DB) SetAgentRunSeconds(key string, runSecs int) error {
	return NewAgentStoreWithDB(d).SetAgentRunSeconds(key, runSecs)
}

func (d *DB) SetAgentTriggerBehavior(key, runMode, mergeMode string, maxParallel int) error {
	return NewAgentStoreWithDB(d).SetAgentTriggerBehavior(key, runMode, mergeMode, maxParallel)
}

func (d *DB) PromptVars(agentID int64) ([]PromptVar, error) {
	return NewAgentStoreWithDB(d).PromptVars(agentID)
}

func (d *DB) CurrentPrompt(agentID int64) (string, error) {
	return NewAgentStoreWithDB(d).CurrentPrompt(agentID)
}

func (d *DB) SeedPromptIfEmpty(agentID int64, tmpl string) error {
	return NewAgentStoreWithDB(d).SeedPromptIfEmpty(agentID, tmpl)
}

func (d *DB) ResetPromptToDefault(agentID int64, tmpl string) (int, error) {
	return NewAgentStoreWithDB(d).ResetPromptToDefault(agentID, tmpl)
}

func (d *DB) SavePrompt(agentID int64, template, note, by string) (int, error) {
	return NewAgentStoreWithDB(d).SavePrompt(agentID, template, note, by)
}

func (d *DB) ListPromptVersions(agentID int64) ([]PromptVersion, error) {
	return NewAgentStoreWithDB(d).ListPromptVersions(agentID)
}

func (s *agentStore) AgentVisible(id int64, kind string) ([]int64, error) {
	return s.db.AgentVisible(id, kind)
}

func (s *agentStore) AgentSkillNames(id int64) ([]string, error) { return s.db.AgentSkillNames(id) }

func (s *agentStore) ListProfiles() ([]*LLMProfile, error) { return s.db.ListProfiles() }

func (s *agentStore) ProfileByID(id int64) (*LLMProfile, error) { return s.db.ProfileByID(id) }

func (s *agentStore) RemoveAgentFromToolBindings(agentKey string) error {
	return s.db.RemoveAgentFromToolBindings(agentKey)
}

func (s *agentStore) DeleteTriggersForAgent(agentKey string) error {
	return s.db.DeleteTriggersForAgent(agentKey)
}

func (s *agentStore) ListTriggersFor(agentKey string) ([]*AgentTrigger, error) {
	return s.db.ListTriggersFor(agentKey)
}

func (s *agentStore) CreateTrigger(t *AgentTrigger) (*AgentTrigger, error) {
	return s.db.CreateTrigger(t)
}

func (s *agentStore) UpdateTrigger(t *AgentTrigger) error { return s.db.UpdateTrigger(t) }

func (s *agentStore) DeleteTrigger(id int64) error { return s.db.DeleteTrigger(id) }
