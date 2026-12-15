// Package component defines application component contracts.
package component

import (
	"context"
	"io"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

// AgentOptions provides global settings, role limits and per-run prompts.
type AgentOptions interface {
	CurrentWebSearch() dto.WebSearchOptions
	NoaCompactionEnabled() bool
	FindingTrafficBindingEnabled() bool
	InjectPlannerConstraints() bool
	InjectWorkerConstraints() bool
	RunPrompts(key string) dto.AgentPrompts
	RoleOptions(key string) dto.AgentRunOptions
}

// AgentConfigs manages Agent configuration, prompts and triggers.
// Prepare preserves lookup and permission checks
// before HTTP body decoding; the returned target contains only value state.
type AgentConfigs interface {
	Ready(context.Context) error
	Prepare(context.Context, string, string) (dto.AgentTarget, error)
	List(context.Context) ([]dto.Agent, error)
	Create(context.Context, dto.AgentCreate) (dto.Agent, error)
	Get(context.Context, string) (dto.AgentDetail, error)
	Update(context.Context, dto.AgentTarget, dto.AgentMeta) error
	Delete(context.Context, dto.AgentTarget) error
	SaveConfig(context.Context, dto.AgentTarget, dto.AgentConfigPatch) error
	SavePrompt(context.Context, dto.AgentTarget, dto.AgentPromptInput) (int, error)
	ResetPrompt(context.Context, dto.AgentTarget) (int, error)
	SaveWrapup(context.Context, dto.AgentTarget, dto.AgentWrapupInput) error
	ResetWrapup(context.Context, dto.AgentTarget) (dto.AgentWrapupDefaults, error)
	SaveTaskTimeoutWrapup(context.Context, dto.AgentTarget, dto.AgentWrapupInput) error
	ResetTaskTimeoutWrapup(context.Context, dto.AgentTarget) (dto.AgentWrapupDefaults, error)
	PromptVersions(context.Context, dto.AgentTarget) ([]dto.PromptVersion, error)
	PromptVars(context.Context, dto.AgentTarget) ([]dto.PromptVar, error)
	PreviewPrompt(context.Context, dto.AgentTarget, dto.AgentPreviewInput) dto.AgentPreview
	ListTriggers(context.Context, dto.AgentTarget) ([]dto.AgentTrigger, error)
	CreateTrigger(context.Context, dto.AgentTarget, dto.AgentTriggerInput) (dto.AgentTrigger, error)
	UpdateTrigger(context.Context, int64, dto.AgentTriggerInput) error
	DeleteTrigger(context.Context, int64) error
}

// Visibility owns Agent-resource visibility. PrepareAgent preserves the Agent
// lookup before decoding a bulk update body.
type Visibility interface {
	Ready(context.Context) error
	PrepareAgent(context.Context, string) (int64, error)
	Agent(context.Context, int64) (dto.AgentVisibility, error)
	SetAgent(context.Context, int64, dto.AgentVisibility) error
	MCP(context.Context, int64) ([]string, error)
	SetMCP(context.Context, dto.MCPVisibilityChange) error
	Skill(context.Context, string) ([]string, error)
	SetSkill(context.Context, dto.SkillVisibilityChange) error
}

// Workspace manages shared workspace files using transport-independent values.
type Workspace interface {
	List(context.Context, string) (dto.WorkspaceList, error)
	Read(context.Context, string) (dto.WorkspaceRead, error)
	Write(context.Context, string, string) (string, error)
	Mkdir(context.Context, string) (string, error)
	Delete(context.Context, string) error
	Download(context.Context, string) (dto.WorkspaceDownload, error)
	PrepareUpload(context.Context, string) (string, error)
	SaveUpload(context.Context, string, dto.WorkspaceUploadFile) (bool, error)
}

// SkillSource exposes a shared skill snapshot and manual sync admission.
// Manual syncs use the application's lifetime, independently of HTTP requests.
type SkillSource interface {
	Root() string
	Status() (dto.SkillSyncStatus, bool)
	Start() error
}

// SkillSync manages Git-backed skill snapshots and publishes explicit changes.
type SkillSync interface {
	Poll(context.Context)
	Stop()
	Start(context.Context) error
	Root() string
	Status() dto.SkillSyncStatus
	PushChanges(context.Context, dto.SkillChangeSet) (dto.SkillPushResult, error)
}

// Release shares the latest-version cache between checking and installation.
type Release interface {
	Latest(context.Context, string, bool) (*dto.Release, error)
	Check(context.Context, dto.UpdateCheckInput, bool) dto.UpdateCheckResult
}

// Update exposes update operations and stream values without runtime handles.
type Update interface {
	Check(context.Context, bool) dto.UpdateCheckResult
	Apply(context.Context) (dto.UpdateApplyResult, error)
	Rollback(context.Context) error
	OpenStream() dto.UpdateStream
	Next(context.Context, uint64) (dto.UpdateProgress, error)
	CloseStream(uint64)
}

// Status exposes service health and live global/task statistics.
type Status interface {
	Health(context.Context) dto.Health
	Stats(context.Context, string) (dto.StatusStats, error)
}

// Tasks provides task management: queries, display metadata, creation,
// deletion, categories, execution control, planning, assets and LLM chains.
type Tasks interface {
	SetActive(context.Context, string) error
	Report(context.Context, string) (string, error)
	Audit(context.Context, string) *dto.TaskAudit
	List(context.Context) (dto.TaskList, error)
	Get(context.Context, string) (*dto.Task, error)
	CheckExists(context.Context, string) error
	UpdateMetadata(context.Context, string, dto.TaskMetadataPatch) (*dto.Task, error)
	Create(context.Context, dto.TaskCreate) (*dto.Task, error)
	Spawn(context.Context, dto.TaskSpawn) (string, error)
	PrepareDelete(context.Context, string) (string, error)
	Delete(context.Context, string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)
	UpdateCategory(context.Context, string, dto.TaskCategoryPatch) (*dto.Task, error)
	UpdateCategoryBatch(context.Context, dto.TaskCategoryBatchInput) (dto.TaskCategoryBatchResult, error)
	Control(context.Context, string, string) (dto.TaskControlResult, error)
	ControlBatch(context.Context, dto.TaskControlBatchInput) (dto.TaskControlBatchResult, error)
	PrepareControlIntent(context.Context, string) (func(), error)
	ControlIntent(context.Context, string, int64, dto.IntentControlInput) (dto.IntentControlResult, error)
	RerunIntent(context.Context, string, string) (dto.IntentRerunResult, error)
	RerunBlocked(context.Context, string) (dto.IntentRerunResult, error)
	SendWorkerMessage(context.Context, string, int64, dto.WorkerMessageInput) (dto.WorkerMessageResult, error)
	Coverage(context.Context, string) (dto.TaskCoverage, error)
	CoverageGraph(context.Context, string) (dto.TaskCoverageGraph, error)
	AssetRefs(context.Context, string, int64) (dto.TaskAssetRefs, error)
	IntentAssets(context.Context, string) ([]dto.IntentAsset, error)
	PrepareAssets(context.Context, string) error
	AttachAssets(context.Context, string, dto.TaskAssetAttachInput) (dto.TaskAssetAttachResult, error)
	DetachAsset(context.Context, string, int64) (int64, error)
	ListScope(context.Context, string) ([]dto.TaskScope, error)
	AddScope(context.Context, string, dto.TaskScopeAddInput) (dto.TaskScope, error)
	DeleteScope(context.Context, string, int64) error
	PrepareGoal(context.Context, string, string) (func(), error)
	ListGoals(context.Context, string) ([]dto.Goal, error)
	AddGoal(context.Context, string, dto.GoalInput) (dto.Goal, error)
	EditGoal(context.Context, string, int64, dto.GoalInput) (dto.Goal, error)
	DeleteGoal(context.Context, string, int64) error
	PrepareConstraint(context.Context, string, string) (func(), error)
	ListConstraints(context.Context, string) ([]dto.Constraint, error)
	AddConstraint(context.Context, string, dto.ConstraintInput) (dto.Constraint, error)
	EditConstraint(context.Context, string, int64, dto.ConstraintInput) (dto.Constraint, error)
	DeleteConstraint(context.Context, string, int64) error
	UpdateLLM(context.Context, string, dto.TaskLLMPatch) (dto.TaskLLMUpdateResult, error)
	LLMResolution(context.Context, string) (dto.TaskLLMRoles, error)
}

// ActivityWriter appends one engine event and returns its committed sequence.
type ActivityWriter interface {
	Append(dto.TaskInfo, dto.ActivityEvent) (int64, error)
}

// TaskIntents owns exploration checks and conditional intent transitions
// used by the task engine. The engine owns execution and cancellation.
type TaskIntents interface {
	HasOpenGoal(expID int64) (bool, error)
	HasActiveIntent(expID int64) (bool, error)
	ClaimNext(expID int64, worker string) *dto.WorkerIntent
	ClaimPaused(expID, id int64) (*dto.WorkerIntent, error)
	TransitionRunning(expID, id int64, next string) error
	BlockForQuota(expID, id int64) error
}

// TaskGoals prepares initial objectives before the task engine starts.
type TaskGoals interface {
	NeedsInitialization(explorationID int64) bool
	Initialize(context.Context, dto.TaskInfo) []string
}

// TaskArchive encodes consistent task data into cold archive snapshots.
type TaskArchive interface {
	SnapshotTaskArchiveWithLLMRecords(taskID int64, llmRecords io.Writer) (*dto.TaskArchiveSnapshot, error)
}

// TaskArchiveWorker owns archive, restore and deletion use cases. Its caller
// owns scheduling and passes the application context to each invocation.
type TaskArchiveWorker interface {
	Recover() bool
	RunOne(context.Context) error
}

// TaskDeletion coordinates staged file/traffic removal and the database commit.
// Live task publication stays with the runtime owner after this operation.
type TaskDeletion interface {
	Delete(string, dto.TaskDeleteOptions) (dto.TaskDeleteResult, error)
}

// TaskArchives manages archive queries and queues work for the existing worker.
type TaskArchives interface {
	List(context.Context, dto.TaskArchiveQuery) (dto.TaskArchivePage, error)
	Get(context.Context, int64) (*dto.TaskArchive, error)
	Queue(context.Context, string) (*dto.TaskArchive, error)
	Restore(context.Context, int64) (*dto.TaskArchive, error)
	Delete(context.Context, int64) (*dto.TaskArchive, error)
	QueueBatch(context.Context, []string) (dto.TaskArchiveBatch, error)
	RestoreBatch(context.Context, []int64) (dto.TaskArchiveBatch, error)
	DeleteBatch(context.Context, []int64) (dto.TaskArchiveBatch, error)
}

// Asset owns asset queries and batch mutations. Ready preserves the database
// availability check before mutation request decoding.
type Asset interface {
	Ready(context.Context) error
	List(context.Context, dto.AssetQuery) (dto.AssetPage, error)
	Counts(context.Context, int64) (map[string]int, error)
	Insert(context.Context, dto.AssetInsert) (dto.AssetInsertResult, error)
	Delete(context.Context, []int64) (int64, error)
}

// Settings owns settings reads, the public runtime view, and ordered partial updates.
type Settings interface {
	Get(context.Context) (dto.Settings, error)
	Update(context.Context, dto.SettingsPatch) (dto.Settings, error)
	TestWebSearch(context.Context, dto.WebSearchTestInput) dto.WebSearchTestResult

	// Configuration reads do not require initialized runtime resources.
	Workers() int
	ConcurrencyLimit() (bool, int)
	NoaCompactionEnabled() bool
	WebSearchOptions(dto.WebSearchState) dto.WebSearchOptions
}

// Chat exposes task chat and attachment use cases without HTTP or runtime handles.
type Chat interface {
	Prepare(context.Context, string) (string, error)
	Send(context.Context, string, dto.ChatInput) (dto.ChatResult, error)
	Status(context.Context, string) (bool, error)
	Stop(context.Context, string) (string, error)
	PrepareUpload(context.Context, string, string) (dto.ChatUploadTarget, error)
	SaveUpload(context.Context, dto.ChatUploadTarget, dto.ChatUploadFile) (dto.ChatAttachment, error)
	FinishUpload(context.Context, dto.ChatUploadTarget)
}

// ChatMentions searches and resolves record references in chat messages.
type ChatMentions interface {
	Compose(context.Context, string) (string, error)
	Search(context.Context, dto.ChatMentionSearch) (dto.ChatMentionPage, error)
}

// Conversation separates request decoding from chat thread use cases. Get runs
// before decoding mutation bodies to preserve the existing error precedence.
type Conversation interface {
	Ready(context.Context) error
	Get(context.Context, int64) (dto.Conversation, error)
	List(context.Context) ([]dto.ConversationListItem, error)
	Create(context.Context, dto.ConversationCreate) (dto.Conversation, error)
	Rename(context.Context, dto.Conversation, dto.ConversationPatch) (dto.Conversation, error)
	UpdateProfile(context.Context, dto.Conversation, *int64) error
	Delete(context.Context, dto.Conversation) error
	DeleteBatch(context.Context, []int64) ([]dto.ConversationDeleteItem, error)
	Messages(context.Context, dto.Conversation, dto.ConversationMessageQuery) (dto.ConversationMessages, error)
	Detail(context.Context, dto.Conversation, int64) (string, error)
	Send(context.Context, dto.Conversation, dto.ChatInput) error
	Stop(context.Context, dto.Conversation) (string, error)
	// StartTurn and RunTurn execute an already-composed background turn without
	// an HTTP request. Callers own conversation creation and its user record.
	StartTurn(dto.Conversation, dto.ConversationTurn)
	RunTurn(dto.Conversation, dto.ConversationTurn)
	// RunNew creates a conversation for agentKey, records the user turn and runs
	// it synchronously through cleanup. Background trigger callers use it so
	// conversation persistence stays in this component.
	RunNew(agentKey, title, message string) error
}

// Trigger owns trigger condition evaluation, queue merge rules, message
// assembly and the business run for one fired event. Queue state and concurrency
// admission stay in internal/runtime/trigger.
type Trigger interface {
	// Init seeds the event watermarks on the scheduler's first pass.
	Init()
	// Tick evaluates every enabled trigger once and submits due events.
	Tick()
	// Fire submits one already-assembled event.
	Fire(dto.TriggerFire)
}

// LLM is the management boundary for /api/llm and its subresources.
type LLM interface {
	Ready(context.Context) error
	Status(context.Context) (dto.LLMStatus, error)
	Configure(context.Context, dto.LLMConfigInput) (dto.LLMStatus, error)
	Test(context.Context, dto.LLMTestInput) (dto.LLMTestResult, error)
	Models(context.Context, dto.LLMModelsInput) (dto.LLMModelsResult, error)
	Profiles(context.Context) ([]dto.LLMProfile, error)
	SaveProfile(context.Context, dto.LLMProfileInput) (int64, error)
	DeleteProfile(context.Context, int64) error
	ActivateProfile(context.Context, int64) error
	RetryPolicy(context.Context) (dto.LLMRetryPolicy, error)
	SaveRetryPolicy(context.Context, dto.LLMRetryPolicy) (dto.LLMRetryPolicy, error)
	Pool(context.Context) (dto.LLMPoolStatus, error)
	ResetPool(context.Context, int64) (dto.LLMPoolStatus, error)
	Records(context.Context, dto.LLMRecordFilter) (dto.LLMRecordPage, error)
	Record(context.Context, int64) (*dto.LLMRecord, error)
	DeleteRecords(context.Context, string) (int64, error)
	RecordTasks(context.Context) ([]dto.LLMTask, error)
	TokenByModel(context.Context, string) ([]dto.ModelTokenStat, error)
}

// SideRequest exposes side-question use cases without HTTP or runtime handles.
// Prepare preserves the existing parent/checkpoint checks before body decoding.
type SideRequest interface {
	Prepare(context.Context, dto.SideRequestParentRef, bool) (dto.SideRequestContext, error)
	History(context.Context, dto.SideRequestContext, int64) (dto.SideRequestHistory, error)
	Submit(context.Context, dto.SideRequestContext, dto.SideRequestInput) (dto.SideRequestSubmission, error)
	Clear(context.Context, dto.SideQuestionParent) error
	Request(context.Context, string) (*dto.SideRequest, error)
	Cancel(context.Context, string) error
}

// Skill owns filesystem skill management and usage results.
type Skill interface {
	CheckWrite(context.Context) error
	CheckName(context.Context, string) error
	CheckFile(context.Context, string, string) error
	GitStatus(context.Context) (dto.SkillSyncStatus, error)
	GitSync(context.Context) (dto.SkillSyncStatus, error)
	List(context.Context) (dto.SkillList, error)
	Create(context.Context, dto.SkillCreate) (string, error)
	Upload(context.Context, dto.SkillUpload) (dto.SkillInstalled, error)
	Delete(context.Context, string) error
	Missing(context.Context, int) ([]dto.SkillStat, error)
	Usage(context.Context, string, int) ([]dto.SkillCall, error)
	UpdateMeta(context.Context, string, dto.SkillMeta) error
	CreateDir(context.Context, string, string) (string, error)
	ListFiles(context.Context, string) ([]string, error)
	ReadFile(context.Context, string, string) (dto.SkillFile, error)
	WriteFile(context.Context, string, string, string) error
	DeletePath(context.Context, string, string) (string, error)
}

// Tokens exposes task and conversation token consumption reports.
type Tokens interface {
	Daily(context.Context, int) ([]dto.DailyTokenBucket, error)
	Conversations(context.Context) ([]dto.ConvTokenSummary, error)
	Usage(context.Context, int) (dto.UsageReport, error)
}

// Statistics exposes read-only command history.
type Statistics interface {
	Commands(context.Context, dto.CommandFilter) (dto.CommandPage, error)
	Tools(context.Context, dto.CommandFilter) ([]dto.ToolStat, error)
}

// PythonInterpreter resolves and seeds the configured script interpreter.
type PythonInterpreter interface {
	Resolve() string
	Seed()
}

// Tool manages the editable catalog. Execution remains owned by the existing runtime.
type Tool interface {
	Ready(context.Context) error
	PrepareUpdate(context.Context, string, bool) (dto.Tool, error)
	List(context.Context) ([]dto.Tool, error)
	Update(context.Context, dto.Tool, dto.ToolUpdate) error
	CreateCustom(context.Context, dto.CustomToolInput) (string, error)
	UpdateCustom(context.Context, dto.Tool, dto.CustomToolInput) error
	DeleteCustom(context.Context, string) error
	TestCustom(context.Context, dto.ToolTestInput) (dto.ToolTestResult, error)
	Reset(context.Context, string) error
	DetectPython(context.Context) (string, error)
}

// Company owns company use cases; Ready preserves availability error precedence.
type Company interface {
	Ready(context.Context) error
	List(context.Context) ([]*dto.CompanyWithScope, error)
	Get(context.Context, int64) (dto.CompanyDetail, error)
	Create(context.Context, dto.CompanyCreate) (dto.CompanyCreateResult, error)
	UpdateScope(context.Context, int64, dto.CompanyScopeUpdate) (dto.CompanyScopeResult, error)
	Delete(context.Context, int64, bool) (int64, error)
	Reattribute(context.Context) error
}

// MCP owns configuration, cached tool descriptions and explicit discovery.
type MCP interface {
	Ready(context.Context) error
	List(context.Context) ([]dto.MCPServer, error)
	Save(context.Context, dto.MCPServer) (int64, error)
	Delete(context.Context, int64) error
	Tools(context.Context, int64) ([]dto.MCPTool, error)
	Refresh(context.Context, int64) ([]dto.MCPTool, error)
	Discover(context.Context, dto.MCPServer) error
	DiscoverEmpty(context.Context) error
}

// AssetSync owns ScopeSentry data-source configuration and asset import use cases.
type AssetSync interface {
	Ready(context.Context) error
	Status(context.Context) (dto.AssetSyncStatus, error)
	Configure(context.Context, dto.AssetSyncDatasource) (dto.AssetSyncDatasourceResult, error)
	Projects(context.Context, dto.AssetSyncQuery) (dto.AssetSyncProjects, error)
	Tasks(context.Context, dto.AssetSyncQuery) (dto.AssetSyncTasks, error)
	Run(context.Context, dto.AssetSyncInput) (dto.AssetSyncResult, error)
}

// Auth owns administrator password rules and token issuance. CheckInitialization
// preserves the existing read-before-decode check; Initialize enforces uniqueness
// atomically in the Store even if concurrent callers pass that preliminary check.
type Auth interface {
	Ready(context.Context) error
	Status(context.Context) (dto.AuthStatus, error)
	CheckInitialization(context.Context) error
	Initialize(context.Context, string) (dto.AuthToken, error)
	Login(context.Context, dto.AuthLogin) (dto.AuthToken, error)
	ChangePassword(context.Context, dto.AuthPasswordChange) error
}

// NotificationDelivery processes pending notifications once; scheduling belongs to cron.
type NotificationDelivery interface {
	DeliverPending(context.Context)
}

// Notify manages notification channels and delivery history without owning background dispatch.
type Notify interface {
	Ready(context.Context) error
	CheckChannel(context.Context, int64) error
	Meta(context.Context) (dto.NotifyMeta, error)
	ListChannels(context.Context) ([]dto.NotifyChannel, error)
	CreateChannel(context.Context, dto.NotifyChannelInput) (int64, error)
	UpdateChannel(context.Context, int64, dto.NotifyChannelInput) (int64, error)
	DeleteChannel(context.Context, int64) error
	TestChannel(context.Context, int64) (dto.NotifyTestResult, error)
	ListDeliveries(context.Context, dto.NotifyDeliveryQuery) (dto.NotifyDeliveryPage, error)
	RetryDelivery(context.Context, int64) error
}

// Logs exposes pure values; subscriptions and channels remain owned by logruntime.
type Logs interface {
	Recent(context.Context, int64, int) dto.LogPage
	History(context.Context, int64, int) (dto.LogHistory, error)
	OpenStream(context.Context, int64) dto.LogStream
	Next(context.Context, uint64) (dto.LogLine, error)
	CloseStream(uint64)
}

// Traffic manages recorded data; downloads expose only metadata and bounded chunks.
type Traffic interface {
	Search(context.Context, dto.TrafficSearch) ([]dto.TrafficMatch, error)
	BlobRange(context.Context, string, int64, int64) (dto.TrafficChunk, error)
	Ready(context.Context) error
	List(context.Context, dto.TrafficQuery) dto.TrafficPage
	Hosts(context.Context) ([]dto.TrafficHost, error)
	DeleteHost(context.Context, string) (int64, error)
	DeleteHosts(context.Context, []string) (int64, error)
	DeleteAll(context.Context) (dto.TrafficPurge, error)
	Exchange(context.Context, string) (dto.TrafficDetail, error)
	OpenBlob(context.Context, string) (dto.TrafficBlob, error)
	ReadBlob(context.Context, uint64) ([]byte, error)
	CloseBlob(uint64)
}

// AssetIntercept manages and enforces global and task-level asset rules.
type AssetIntercept interface {
	Ready(context.Context) error
	ListRules(context.Context) ([]dto.AssetInterceptRule, error)
	CreateRule(context.Context, dto.AssetInterceptRuleInput) (dto.AssetInterceptRule, error)
	UpdateRule(context.Context, int64, dto.AssetInterceptRuleInput) (dto.AssetInterceptRule, error)
	DeleteRule(context.Context, int64) error
	ToggleRule(context.Context, int64, bool) error

	ListTaskRules(ctx context.Context, taskID int64) ([]dto.AssetInterceptRule, error)
	CreateTaskRule(ctx context.Context, taskID int64, in dto.TaskAssetInterceptRuleInput) (dto.AssetInterceptRule, error)
	UpdateTaskRule(ctx context.Context, taskID, ruleID int64, in dto.TaskAssetInterceptRuleInput) (dto.AssetInterceptRule, error)
	DeleteTaskRule(ctx context.Context, taskID, ruleID int64) (bool, error)
	ToggleTaskRule(ctx context.Context, taskID, ruleID int64, enabled bool) error

	// CheckAssetsIntercept returns rejection descriptions in asset query order.
	CheckAssetsIntercept(ctx context.Context, taskID int64, ids []int64) ([]string, error)
	// CheckAssetInputs returns rejection messages keyed by the original batch index.
	CheckAssetInputs(ctx context.Context, taskID int64, inputs []dto.AssetInterceptTarget) map[int]string
}

// Intercept manages approval rules, records and live configuration.
type Intercept interface {
	InterceptPolicy
	Ready(context.Context) error
	ListRules(ctx context.Context) ([]dto.InterceptRule, error)
	CreateRule(ctx context.Context, in dto.InterceptRuleInput) (dto.InterceptRule, error)
	UpdateRule(ctx context.Context, id int64, in dto.InterceptRuleInput) (dto.InterceptRule, error)
	DeleteRule(ctx context.Context, id int64) error
	ToggleRule(ctx context.Context, id int64, enabled bool) error
	ListPending(ctx context.Context) ([]dto.InterceptPending, error)
	GetOne(ctx context.Context, id int64) (*dto.InterceptPending, error)
	History(ctx context.Context, q dto.InterceptQuery) (dto.InterceptPage, error)
	Detail(ctx context.Context, id int64) (*dto.InterceptDetail, error)
	Execution(ctx context.Context, id, conversation int64) (*dto.InterceptExecution, error)
	Decide(_ context.Context, id int64, decision string) error
	GetToolConfig(context.Context) ([]string, error)
	SetToolConfig(_ context.Context, tools []string) error
	GetJudgeConfig(context.Context) (dto.InterceptJudgeConfig, error)
	SetJudgeConfig(_ context.Context, in dto.InterceptJudgeConfig) error
	JudgeUsage(_ context.Context, days int) (dto.JudgeUsage, error)
}

// InterceptPolicy is the tool hook's sole business dependency.
type InterceptPolicy interface {
	Check(context.Context, string, []byte) dto.InterceptCheck
}

// Exploration queries stored exploration history and observes the existing event
// stream. Stream invokes emit serially; nil marks a heartbeat/initial flush.
type Exploration interface {
	ExplorationFindings
	ExplorationFindingActions
	Frontier(context.Context, string, int) ([]dto.ExplorationNode, error)
	Intents(context.Context, dto.ExplorationIntentQuery) (dto.ExplorationIntentPage, error)
	Graph(context.Context, string) (dto.ExplorationGraph, error)
	Nodes(context.Context, dto.ExplorationNodeQuery) (dto.ExplorationNodePage, error)
	Activity(context.Context, dto.ExplorationActivityQuery) (dto.ExplorationActivityPage, error)
	History(context.Context, dto.ExplorationHistoryQuery) (dto.ExplorationHistoryPage, error)
	Detail(context.Context, string, int64) (string, error)
	Tokens(context.Context, string) (dto.ExplorationTokens, error)
	MainSessions(context.Context, string) (dto.ExplorationMainSessions, error)
	NewMainSession(context.Context, string) (dto.ExplorationNewMainSession, error)
	PrepareStream(context.Context, string) (dto.ExplorationTask, error)
	Stream(context.Context, dto.ExplorationTask, dto.ExplorationActivityQuery, func(*dto.Activity) error) error
}

// ExplorationFindings manages stored finding records and evidence, including
// reads of retest history.
type ExplorationFindings interface {
	FindingsReady(context.Context) error
	Findings(context.Context, dto.FindingQuery) (dto.FindingPage, error)
	FindingGroups(context.Context, dto.FindingQuery) (dto.FindingGroupPage, error)
	FindingAssetTree(context.Context, dto.FindingFilter) (*dto.FindingAssetTree, error)
	FindingStats(context.Context) (*dto.FindingStats, error)
	GetFinding(context.Context, int64, string) (dto.Finding, error)
	FindingLineage(context.Context, int64) (dto.ExplorationGraph, error)
	PatchFinding(context.Context, int64, dto.FindingPatch) (dto.Finding, error)
	DeleteFinding(context.Context, int64) error
	FindingRetests(context.Context, int64) ([]dto.FindingRetest, error)
	ActiveFindingRetests(context.Context) ([]dto.ActiveFindingRetest, error)
	ExportFindings(context.Context, dto.FindingExportQuery) (dto.FindingDownload, error)
	ReadFindingDownload(context.Context, uint64, int) ([]byte, error)
	SeekFindingDownload(context.Context, uint64, int64, int) (int64, error)
	CloseFindingDownload(uint64)
	FindingTrafficAccess(context.Context, int64, string, bool) error
	FindingTraffic(context.Context, int64) (dto.FindingTraffic, error)
	BindFindingTraffic(context.Context, int64, []dto.TrafficRef) (dto.FindingTraffic, error)
	EditFindingTraffic(context.Context, dto.FindingTrafficEdit) error
	FindingTrafficDetail(context.Context, int64, int64) (dto.FindingTrafficDetail, error)
	FindingTrafficBinding(context.Context, int64, int64) (dto.FindingTrafficBinding, error)
	FindingTrafficPreview(context.Context, dto.TrafficEvidenceSnapshot, string, int64, int64) (dto.FindingEvidencePreview, error)
	FindingTrafficDownload(context.Context, dto.FindingTrafficBinding, string) (dto.FindingDownload, error)
}

// ExplorationFindingActions starts follow-up work from a stored finding. This
// contract owns validation and orchestration; graph writes, admission, live
// activity and conversation launch use the shared runtime primitives directly.
type ExplorationFindingActions interface {
	DeepenFinding(context.Context, dto.FindingDeepen) (dto.FindingDeepenResult, error)
	StartFindingRetest(context.Context, dto.FindingRetestStart) (dto.FindingRetestStartResult, error)
}

// FindingEvidence coordinates recording, binding and portable evidence bodies.
// Callbacks run under the evidence lock and must not acquire it again.
// No transaction or persistent record escapes this interface.
type FindingEvidence interface {
	Record(context.Context, dto.RecordFindingInput, []dto.TrafficRef) (*dto.RecordedFinding, error)
	Bind(context.Context, int64, []dto.TrafficRef) (*dto.FindingTraffic, error)
	WithBinding(context.Context, int64, int64, func(dto.FindingTrafficBinding) error) error
	Preview(dto.TrafficEvidenceSnapshot, string, int64, int64) (dto.FindingEvidencePreview, error)
	CopySnapshots(context.Context, []dto.TrafficEvidenceSnapshot, string) error
	WithInstalledSnapshots(context.Context, []dto.TrafficEvidenceSnapshot, string, func() error) error
	Collect(context.Context, time.Time) error
}

// TaskCategories manages reusable task labels and their live task counts.
type TaskCategories interface {
	List(context.Context) ([]dto.TaskCategory, error)
	Create(context.Context, string) (*dto.TaskCategory, error)
	Rename(context.Context, int64, string) (*dto.TaskCategory, error)
	Delete(context.Context, int64) error
}

// TaskTemplates manages reusable task presets without owning task runtime state.
type TaskTemplates interface {
	Ready(context.Context) error
	List(context.Context) ([]dto.TaskTemplate, error)
	Create(context.Context, dto.TaskTemplateInput) (*dto.TaskTemplate, error)
	Update(context.Context, int64, dto.TaskTemplatePatch) (*dto.TaskTemplate, error)
	Delete(context.Context, int64) error
}

// SideRequestMaintenance is invoked by startup, shutdown and task archival.
type SideRequestMaintenance interface {
	Recover(context.Context) error
	Flush()
	DrainTask(context.Context, string) error
}
