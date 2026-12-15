package server

import (
	"context"
	"sync"

	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/Autumn-27/artex/internal/explorationruntime"
	interceptruntime "github.com/Autumn-27/artex/internal/interceptruntime"
	convruntime "github.com/Autumn-27/artex/internal/runtime/conversation"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/traffic"
)

// Runtime owns the process-wide resources and shared runtime state borrowed by
// the application: the database pool, stores, model/settings/intercept state,
// traffic recorder, skill sync and turn registries. It initializes those
// resources and publishes the runtime bindings; it does not execute task
// business or assemble tools.
//
// The zero value is not usable; construct it through New, which wires the
// task coordinator and task loops to the same instance.
type Runtime struct {
	runtimeOnce   sync.Once
	runtimeConfig *config.Config
	runtimeErr    error

	life      *Lifetime
	runs      *taskruntime.Runs
	deadlines taskruntime.Deadlines
	work      taskruntime.WorkControl
	events    explorationruntime.Publisher
	agents    llmruntime.TaskExecution
	ctx       context.Context

	// Data plane. The application entry point owns the database pool; the
	// stores and registry borrow it and live for the application's lifetime.
	pg        *db.DB
	taskStore db.TaskStore
	dir       string

	registry     *taskruntime.Registry
	registryOnce sync.Once

	models         *llmruntime.Runtime
	modelsOnce     sync.Once
	resourceConfig *config.Config

	settingsState   settingsruntime.State
	interceptor     component.InterceptPolicy
	interceptState  *interceptruntime.State
	interceptModels *llmruntime.ReviewModels
	traffic         *traffic.Traffic

	configPath              string
	sideRequestOutputTokens int
	skillDir                string // root directory for skill subdirectories
	skillSync               component.SkillSync

	// Task turns own their state separately from standalone conversations.
	chatTurns         chatruntime.State
	conversationTurns convruntime.State

	side            *sideruntime.State
	sideMaintenance component.SideRequestMaintenance
	evidence        component.FindingEvidence
}
