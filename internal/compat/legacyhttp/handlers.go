// Package legacyhttp bridges the HTTP handlers that still belong to server.
// It contains no route patterns, business rules, or shared mutable state.
// Remove each field as its handler migrates to api/handler; remove this package
// once router can construct all handlers directly.
package legacyhttp

import "net/http"

// Handlers holds bound legacy HTTP methods without exposing Server or Manager.
// This is a migration adapter, not a dependency container for new handlers.
type Handlers struct {
	Health                   http.HandlerFunc
	Stats                    http.HandlerFunc
	UpdateCheck              http.HandlerFunc
	UpdateApply              http.HandlerFunc
	UpdateRollback           http.HandlerFunc
	UpdateStream             http.HandlerFunc
	ListTasks                http.HandlerFunc
	CreateTask               http.HandlerFunc
	PgListTaskCategories     http.HandlerFunc
	PgCreateTaskCategory     http.HandlerFunc
	PgRenameTaskCategory     http.HandlerFunc
	PgDeleteTaskCategory     http.HandlerFunc
	UpdateTasksCategoryBatch http.HandlerFunc
	PgListTaskTemplates      http.HandlerFunc
	PgCreateTaskTemplate     http.HandlerFunc
	PgUpdateTaskTemplate     http.HandlerFunc
	PgDeleteTaskTemplate     http.HandlerFunc
	GetTask                  http.HandlerFunc
	UpdateTaskMetadata       http.HandlerFunc
	UpdateTaskCategory       http.HandlerFunc
	TaskInterceptListRules   http.HandlerFunc
	TaskInterceptCreateRule  http.HandlerFunc
	TaskInterceptUpdateRule  http.HandlerFunc
	TaskInterceptDeleteRule  http.HandlerFunc
	TaskInterceptToggleRule  http.HandlerFunc
	ControlTasksBatch        http.HandlerFunc
	ListTaskArchives         http.HandlerFunc
	GetTaskArchive           http.HandlerFunc
	QueueTaskArchive         http.HandlerFunc
	QueueTaskArchivesBatch   http.HandlerFunc
	QueueTaskArchiveRestore  http.HandlerFunc
	RestoreTaskArchivesBatch http.HandlerFunc
	QueueTaskArchiveDelete   http.HandlerFunc
	DeleteTaskArchivesBatch  http.HandlerFunc
	TaskCoverage             http.HandlerFunc
	TaskCoverageGraph        http.HandlerFunc
	TaskAssetRefs            http.HandlerFunc
	AttachTaskAssets         http.HandlerFunc
	DetachTaskAsset          http.HandlerFunc
	TaskIntentAssets         http.HandlerFunc
	TaskScopeList            http.HandlerFunc
	TaskScopeAdd             http.HandlerFunc
	TaskScopeDelete          http.HandlerFunc
	ListGoals                http.HandlerFunc
	AddGoal                  http.HandlerFunc
	EditGoal                 http.HandlerFunc
	DeleteGoal               http.HandlerFunc
	ListConstraints          http.HandlerFunc
	AddConstraint            http.HandlerFunc
	EditConstraint           http.HandlerFunc
	DeleteConstraint         http.HandlerFunc
	Control                  http.HandlerFunc
	UpdateTaskLLMProfiles    http.HandlerFunc
	TaskLLMResolutionHandler http.HandlerFunc
	ControlIntent            http.HandlerFunc
	SendWorkerMessage        http.HandlerFunc
	RerunIntent              http.HandlerFunc
	RerunBlocked             http.HandlerFunc
	SetActive                http.HandlerFunc
	NewMainSession           http.HandlerFunc
	TokenDailyStats          http.HandlerFunc
	ConversationTokens       http.HandlerFunc
	GetAudit                 http.HandlerFunc
	Gc                       http.HandlerFunc
	TestWebSearch            http.HandlerFunc
	GetReport                http.HandlerFunc
	PgDeleteTask             http.HandlerFunc
	PgListAgents             http.HandlerFunc
	PgCreateAgent            http.HandlerFunc
	PgGetAgent               http.HandlerFunc
	PgUpdateAgent            http.HandlerFunc
	PgDeleteAgent            http.HandlerFunc
	PgSaveAgentConfig        http.HandlerFunc
	PgSavePrompt             http.HandlerFunc
	PgResetPrompt            http.HandlerFunc
	PgSaveWrapup             http.HandlerFunc
	PgResetWrapup            http.HandlerFunc
	PgSaveTaskTimeoutWrapup  http.HandlerFunc
	PgResetTaskTimeoutWrapup http.HandlerFunc
	PgListTriggers           http.HandlerFunc
	PgCreateTrigger          http.HandlerFunc
	PgUpdateTrigger          http.HandlerFunc
	PgDeleteTrigger          http.HandlerFunc
	PgListPromptVersions     http.HandlerFunc
	PgPromptVars             http.HandlerFunc
	PgPreviewPrompt          http.HandlerFunc
	AssetInterceptListRules  http.HandlerFunc
	AssetInterceptCreateRule http.HandlerFunc
	AssetInterceptUpdateRule http.HandlerFunc
	AssetInterceptDeleteRule http.HandlerFunc
	AssetInterceptToggleRule http.HandlerFunc
	WebUI                    http.Handler
}
