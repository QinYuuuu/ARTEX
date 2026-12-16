package startup

import (
	"os"
	"path/filepath"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	"github.com/stretchr/testify/require"
)

// Use private models and task state unless the test supplied its own.
func testAssembly(rt *Setup) *Setup {
	if rt.taskStore == nil {
		rt.taskStore = &mockdb.MockTaskStore{}
	}
	if rt.settingsStore == nil {
		rt.settingsStore = &mockdb.MockSettingsStore{}
	}
	if rt.nodeStore == nil {
		rt.nodeStore = &mockdb.MockExplorationNodeStore{}
	}
	if rt.edgeStore == nil {
		rt.edgeStore = &mockdb.MockExplorationEdgeStore{}
	}
	if rt.registry == nil {
		rt.registry = taskruntime.NewRegistry()
	}
	if rt.models == nil {
		rt.models = &llmruntime.Runtime{}
	}
	return rt
}

func (s *Setup) shutdownForTest() {
	if s.life != nil {
		s.life.shutdownForTest()
	}
}

func TestRuntimeConfigReturnsIndependentStartupSnapshot(t *testing.T) {
	t.Setenv("ARTEX_BTW_MAX_OUTPUT_TOKENS", "8192")
	t.Setenv("ARTEX_SKILL_DIR", "changed-environment")
	s := testAssembly(&Setup{life: &Resources{}})
	t.Cleanup(s.shutdownForTest)
	input := &config.Config{
		DataDir: t.TempDir(), SkillDir: t.TempDir(), FilePath: filepath.Join(t.TempDir(), "startup.json"),
		SideRequestOutputTokens: 2048,
	}
	input.Database.DSN = "private"
	require.NoError(t, s.initRuntimeResources(input))
	require.NoError(t, (&runtimeBindings{ctx: t.Context()}).bind(s))
	bound := s.runtimeConfig
	cfg := s.RuntimeConfig()
	require.Equal(t, *bound, cfg)
	require.Equal(t, s.dir, cfg.DataDir)
	require.Equal(t, input.SkillDir, cfg.SkillDir)
	require.Equal(t, input.FilePath, cfg.FilePath)
	require.Equal(t, 2048, cfg.SideRequestOutputTokens)
	require.Empty(t, cfg.Database.DSN, "runtime bindings must not retain database credentials")
	require.NotEmpty(t, cfg.RuntimeID)
	cfg.RuntimeID = ""
	cfg.SkillDir = ""
	require.NotEmpty(t, s.RuntimeConfig().RuntimeID)
	require.Equal(t, input.SkillDir, s.RuntimeConfig().SkillDir)
	require.NotEmpty(t, s.life.bindings)
}

func TestResourcesAllowOnlyOneOwner(t *testing.T) {
	var app Resources
	defer app.shutdownForTest()
	cfg := &config.Config{DataDir: t.TempDir()}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- (testAssembly(&Setup{life: &app})).initRuntimeResources(cfg)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorContains(t, second, "already in use")
}

func TestShutdownDuringResourceInitialization(t *testing.T) {
	var app Resources
	s := testAssembly(&Setup{life: &app})
	cfg := &config.Config{DataDir: t.TempDir()}
	done := make(chan error, 1)
	go func() { done <- s.initRuntimeResources(cfg) }()
	stopped := make(chan struct{})
	go func() {
		app.shutdownForTest()
		close(stopped)
	}()
	err := <-done
	<-stopped
	if err == nil {
		_, lookupErr := trafficruntime.Lookup(s.runtimeConfig)
		require.Error(t, lookupErr, "shutdown must release the startup binding")
	} else {
		require.ErrorContains(t, err, "closed")
	}
	require.Nil(t, app.resources)
	require.Nil(t, app.closeModels)
	require.ErrorContains(t, (testAssembly(&Setup{life: &app})).initRuntimeResources(cfg), "closed")
}

func TestResourcesCanRetryFailedInitialization(t *testing.T) {
	var app Resources
	defer app.shutdownForTest()
	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	first := testAssembly(&Setup{life: &app})
	require.Error(t, first.initRuntimeResources(&config.Config{DataDir: path}))
	require.Nil(t, app.resources)
	require.Nil(t, app.closeModels)

	retry := testAssembly(&Setup{life: &app})
	require.NoError(t, retry.initRuntimeResources(&config.Config{DataDir: t.TempDir()}))
	_, err := trafficruntime.Lookup(retry.runtimeConfig)
	require.NoError(t, err)
	app.shutdownForTest()
	_, err = trafficruntime.Lookup(retry.runtimeConfig)
	require.Error(t, err)
}

func TestRuntimeResourcesDoNotInitializeDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	var app Resources
	s := testAssembly(&Setup{life: &app, registry: taskruntime.Get()})
	require.NoError(t, s.initRuntimeResources(&config.Config{DataDir: t.TempDir()}))
	t.Cleanup(func() { app.shutdownForTest() })
	require.Nil(t, db.GetDB(), "constructing runtime resources must not initialize the database")
	require.Same(t, taskruntime.Get(), s.registry)
}
