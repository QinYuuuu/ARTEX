// Package handler defines HTTP handler contracts used by the router.
package handler

import "net/http"

type StatusHandler interface {
	Health(http.ResponseWriter, *http.Request)
	Stats(http.ResponseWriter, *http.Request)
	GC(http.ResponseWriter, *http.Request)
}

type TasksHandler interface {
	SetActive(http.ResponseWriter, *http.Request)
	GetReport(http.ResponseWriter, *http.Request)
	GetAudit(http.ResponseWriter, *http.Request)
	List(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	UpdateMetadata(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	UpdateCategory(http.ResponseWriter, *http.Request)
	UpdateCategoryBatch(http.ResponseWriter, *http.Request)
	Control(http.ResponseWriter, *http.Request)
	ControlBatch(http.ResponseWriter, *http.Request)
	ControlIntent(http.ResponseWriter, *http.Request)
	RerunIntent(http.ResponseWriter, *http.Request)
	RerunBlocked(http.ResponseWriter, *http.Request)
	SendWorkerMessage(http.ResponseWriter, *http.Request)
	Coverage(http.ResponseWriter, *http.Request)
	CoverageGraph(http.ResponseWriter, *http.Request)
	AssetRefs(http.ResponseWriter, *http.Request)
	IntentAssets(http.ResponseWriter, *http.Request)
	AttachAssets(http.ResponseWriter, *http.Request)
	DetachAsset(http.ResponseWriter, *http.Request)
	ListScope(http.ResponseWriter, *http.Request)
	AddScope(http.ResponseWriter, *http.Request)
	DeleteScope(http.ResponseWriter, *http.Request)
	ListGoals(http.ResponseWriter, *http.Request)
	AddGoal(http.ResponseWriter, *http.Request)
	EditGoal(http.ResponseWriter, *http.Request)
	DeleteGoal(http.ResponseWriter, *http.Request)
	ListConstraints(http.ResponseWriter, *http.Request)
	AddConstraint(http.ResponseWriter, *http.Request)
	EditConstraint(http.ResponseWriter, *http.Request)
	DeleteConstraint(http.ResponseWriter, *http.Request)
	UpdateLLM(http.ResponseWriter, *http.Request)
	LLMResolution(http.ResponseWriter, *http.Request)
}

type TaskArchiveHandler interface {
	List(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Queue(http.ResponseWriter, *http.Request)
	Restore(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	QueueBatch(http.ResponseWriter, *http.Request)
	RestoreBatch(http.ResponseWriter, *http.Request)
	DeleteBatch(http.ResponseWriter, *http.Request)
}

// VisibilityHandler serves fixed MCP, Skill and Agent visibility endpoints.
type VisibilityHandler interface {
	Agent(http.ResponseWriter, *http.Request)
	SetAgent(http.ResponseWriter, *http.Request)
	MCP(http.ResponseWriter, *http.Request)
	SetMCP(http.ResponseWriter, *http.Request)
	Skill(http.ResponseWriter, *http.Request)
	SetSkill(http.ResponseWriter, *http.Request)
}

type WorkspaceHandler interface {
	List(http.ResponseWriter, *http.Request)
	Read(http.ResponseWriter, *http.Request)
	Write(http.ResponseWriter, *http.Request)
	Mkdir(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Download(http.ResponseWriter, *http.Request)
	Upload(http.ResponseWriter, *http.Request)
}

// SettingsHandler serves runtime settings reads and partial updates.
type SettingsHandler interface {
	Get(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	TestWebSearch(http.ResponseWriter, *http.Request)
}

// AssetHandler serves asset queries and batch mutations.
type AssetHandler interface {
	List(http.ResponseWriter, *http.Request)
	Counts(http.ResponseWriter, *http.Request)
	Insert(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
}

// ChatHandler is the HTTP boundary for chat routes.
type ChatHandler interface {
	SearchMentions(http.ResponseWriter, *http.Request)
	Send(http.ResponseWriter, *http.Request)
	Upload(http.ResponseWriter, *http.Request)
	Status(http.ResponseWriter, *http.Request)
	Stop(http.ResponseWriter, *http.Request)
}

// SideRequestHandler is the HTTP boundary for side-question routes.
type SideRequestHandler interface {
	Conversation(http.ResponseWriter, *http.Request)
	Main(http.ResponseWriter, *http.Request)
	Worker(http.ResponseWriter, *http.Request)
	Events(http.ResponseWriter, *http.Request)
	Cancel(http.ResponseWriter, *http.Request)
}

// ConversationHandler is the HTTP boundary for chat-thread routes.
type ConversationHandler interface {
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	DeleteBatch(http.ResponseWriter, *http.Request)
	Rename(http.ResponseWriter, *http.Request)
	UpdateProfile(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Messages(http.ResponseWriter, *http.Request)
	Send(http.ResponseWriter, *http.Request)
	Stop(http.ResponseWriter, *http.Request)
	Detail(http.ResponseWriter, *http.Request)
}

// SkillHandler exposes the filesystem skill HTTP endpoints.
type SkillHandler interface {
	GitStatus(http.ResponseWriter, *http.Request)
	GitSync(http.ResponseWriter, *http.Request)
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Upload(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Missing(http.ResponseWriter, *http.Request)
	Usage(http.ResponseWriter, *http.Request)
	UpdateMeta(http.ResponseWriter, *http.Request)
	CreateDir(http.ResponseWriter, *http.Request)
	ListFiles(http.ResponseWriter, *http.Request)
	ReadFile(http.ResponseWriter, *http.Request)
	WriteFile(http.ResponseWriter, *http.Request)
	DeletePath(http.ResponseWriter, *http.Request)
}

// ToolHandler exposes tool catalog management endpoints.
type ToolHandler interface {
	List(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	CreateCustom(http.ResponseWriter, *http.Request)
	TestCustom(http.ResponseWriter, *http.Request)
	UpdateCustom(http.ResponseWriter, *http.Request)
	DeleteCustom(http.ResponseWriter, *http.Request)
	DetectPython(http.ResponseWriter, *http.Request)
	Reset(http.ResponseWriter, *http.Request)
}

// LLMHandler is the HTTP boundary for model management.
type LLMHandler interface {
	Status(http.ResponseWriter, *http.Request)
	Configure(http.ResponseWriter, *http.Request)
	Test(http.ResponseWriter, *http.Request)
	Models(http.ResponseWriter, *http.Request)
	Profiles(http.ResponseWriter, *http.Request)
	SaveProfile(http.ResponseWriter, *http.Request)
	DeleteProfile(http.ResponseWriter, *http.Request)
	ActivateProfile(http.ResponseWriter, *http.Request)
	RetryPolicy(http.ResponseWriter, *http.Request)
	SaveRetryPolicy(http.ResponseWriter, *http.Request)
	Pool(http.ResponseWriter, *http.Request)
	ResetPool(http.ResponseWriter, *http.Request)
	Records(http.ResponseWriter, *http.Request)
	Record(http.ResponseWriter, *http.Request)
	RecordTasks(http.ResponseWriter, *http.Request)
	DeleteRecords(http.ResponseWriter, *http.Request)
	TokenByModel(http.ResponseWriter, *http.Request)
}

// TokensHandler serves global token consumption reports.
type TokensHandler interface {
	Daily(http.ResponseWriter, *http.Request)
	Conversations(http.ResponseWriter, *http.Request)
	Usage(http.ResponseWriter, *http.Request)
}

// StatisticsHandler serves read-only command history.
type StatisticsHandler interface {
	Commands(http.ResponseWriter, *http.Request)
	Tools(http.ResponseWriter, *http.Request)
}

// CompanyHandler serves company management and scope mutations.
type CompanyHandler interface {
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	UpdateScope(http.ResponseWriter, *http.Request)
	Reattribute(http.ResponseWriter, *http.Request)
}

// MCPHandler serves MCP configuration and cached tool discovery endpoints.
type MCPHandler interface {
	List(http.ResponseWriter, *http.Request)
	Save(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	Tools(http.ResponseWriter, *http.Request)
	Refresh(http.ResponseWriter, *http.Request)
}

// AssetSyncHandler serves the ScopeSentry synchronization endpoints.
type AssetSyncHandler interface {
	Status(http.ResponseWriter, *http.Request)
	Configure(http.ResponseWriter, *http.Request)
	Projects(http.ResponseWriter, *http.Request)
	Tasks(http.ResponseWriter, *http.Request)
	Run(http.ResponseWriter, *http.Request)
}

// AuthHandler serves administrator authentication endpoints.
type AuthHandler interface {
	Status(http.ResponseWriter, *http.Request)
	Init(http.ResponseWriter, *http.Request)
	Login(http.ResponseWriter, *http.Request)
	ChangePassword(http.ResponseWriter, *http.Request)
}

type ExplorationHandler interface {
	Findings(http.ResponseWriter, *http.Request)
	FindingGroups(http.ResponseWriter, *http.Request)
	FindingAssetTree(http.ResponseWriter, *http.Request)
	FindingStats(http.ResponseWriter, *http.Request)
	ExportFindings(http.ResponseWriter, *http.Request)
	GetFinding(http.ResponseWriter, *http.Request)
	FindingLineage(http.ResponseWriter, *http.Request)
	PatchFinding(http.ResponseWriter, *http.Request)
	DeleteFinding(http.ResponseWriter, *http.Request)
	DeepenFinding(http.ResponseWriter, *http.Request)
	StartFindingRetest(http.ResponseWriter, *http.Request)
	FindingRetests(http.ResponseWriter, *http.Request)
	ActiveFindingRetests(http.ResponseWriter, *http.Request)
	FindingTraffic(http.ResponseWriter, *http.Request)
	BindFindingTraffic(http.ResponseWriter, *http.Request)
	EditFindingTraffic(http.ResponseWriter, *http.Request)
	FindingTrafficDetail(http.ResponseWriter, *http.Request)
	FindingTrafficBody(http.ResponseWriter, *http.Request)
	Frontier(http.ResponseWriter, *http.Request)
	Intents(http.ResponseWriter, *http.Request)
	Graph(http.ResponseWriter, *http.Request)
	Nodes(http.ResponseWriter, *http.Request)
	Activity(http.ResponseWriter, *http.Request)
	History(http.ResponseWriter, *http.Request)
	Detail(http.ResponseWriter, *http.Request)
	Tokens(http.ResponseWriter, *http.Request)
	MainSessions(http.ResponseWriter, *http.Request)
	NewMainSession(http.ResponseWriter, *http.Request)
	Stream(http.ResponseWriter, *http.Request)
}

// AgentsHandler serves Agent management and its trigger editor.
type AgentsHandler interface {
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Get(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
	SaveConfig(http.ResponseWriter, *http.Request)
	SavePrompt(http.ResponseWriter, *http.Request)
	ResetPrompt(http.ResponseWriter, *http.Request)
	SaveWrapup(http.ResponseWriter, *http.Request)
	ResetWrapup(http.ResponseWriter, *http.Request)
	SaveTaskTimeoutWrapup(http.ResponseWriter, *http.Request)
	ResetTaskTimeoutWrapup(http.ResponseWriter, *http.Request)
	ListTriggers(http.ResponseWriter, *http.Request)
	CreateTrigger(http.ResponseWriter, *http.Request)
	UpdateTrigger(http.ResponseWriter, *http.Request)
	DeleteTrigger(http.ResponseWriter, *http.Request)
	PromptVersions(http.ResponseWriter, *http.Request)
	PromptVars(http.ResponseWriter, *http.Request)
	PreviewPrompt(http.ResponseWriter, *http.Request)
}

// TaskCategoryHandler serves task category management endpoints.
type TaskCategoryHandler interface {
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Rename(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
}

// TaskTemplateHandler serves task preset management endpoints.
type TaskTemplateHandler interface {
	List(http.ResponseWriter, *http.Request)
	Create(http.ResponseWriter, *http.Request)
	Update(http.ResponseWriter, *http.Request)
	Delete(http.ResponseWriter, *http.Request)
}
