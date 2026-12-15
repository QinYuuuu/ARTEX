package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFindingRetesterSeedAtomicity(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewAgentStoreWithDB(d)
	ctx := t.Context()
	const flag = "finding_retester_seed_v1"
	settingsStore := NewSettingsStoreWithDB(d)
	require.NoError(t, settingsStore.SetSetting(flag, "false"))
	// Reject the last write, after both the agent and prompt have been inserted.
	_, err := d.BunDB.DB.Exec(`ALTER TABLE settings ADD CONSTRAINT test_seed_flag CHECK (key <> 'finding_retester_seed_v1' OR value <> 'true')`)
	require.NoError(t, err)
	require.Error(t, store.SeedFindingRetester(ctx, "initial prompt"))
	a, err := store.GetAgentByKey(FindingRetestAgentKey)
	require.NoError(t, err)
	require.Nil(t, a)
	var prompts int
	require.NoError(t, d.BunDB.DB.QueryRow(`SELECT count(*) FROM agent_prompts WHERE template_text='initial prompt'`).Scan(&prompts))
	require.Zero(t, prompts)
	value, _, err := settingsStore.GetSetting(flag)
	require.NoError(t, err)
	require.Equal(t, "false", value)
	_, err = d.BunDB.DB.Exec(`ALTER TABLE settings DROP CONSTRAINT test_seed_flag`)
	require.NoError(t, err)
	require.NoError(t, store.SeedFindingRetester(ctx, "initial prompt"))
	a, err = store.GetAgentByKey(FindingRetestAgentKey)
	require.NoError(t, err)
	require.NotNil(t, a)
	require.False(t, a.Builtin)
	prompt, err := store.CurrentPrompt(a.ID)
	require.NoError(t, err)
	require.Equal(t, "initial prompt", prompt)
	_, err = store.SavePrompt(a.ID, "user prompt", "test", "test")
	require.NoError(t, err)
	require.NoError(t, store.SeedFindingRetester(ctx, "replacement"))
	prompt, err = store.CurrentPrompt(a.ID)
	require.NoError(t, err)
	require.Equal(t, "user prompt", prompt)
	require.NoError(t, store.DeleteAgent(FindingRetestAgentKey))
	require.NoError(t, store.SeedFindingRetester(ctx, "replacement"))
	a, err = store.GetAgentByKey(FindingRetestAgentKey)
	require.NoError(t, err)
	require.Nil(t, a, "a completed seed must not recreate an agent deleted by the user")
}

func TestFindingRetesterSeedExistingAgent(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewAgentStoreWithDB(d)
	a, err := store.CreateAgent(FindingRetestAgentKey, "custom", "custom description")
	require.NoError(t, err)
	_, err = store.SavePrompt(a.ID, "custom prompt", "test", "test")
	require.NoError(t, err)
	require.NoError(t, store.SeedFindingRetester(t.Context(), "default"))
	got, err := store.GetAgentByKey(a.Key)
	require.NoError(t, err)
	require.Equal(t, a, got)
	prompt, err := store.CurrentPrompt(a.ID)
	require.NoError(t, err)
	require.Equal(t, "custom prompt", prompt)
	value, found, err := NewSettingsStoreWithDB(d).GetSetting("finding_retester_seed_v1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "true", value)
}

func TestFindingRetesterSeedConcurrent(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewAgentStoreWithDB(d)
	const workers = 8
	start, results := make(chan struct{}), make(chan error, workers)
	for range workers {
		go func() {
			<-start
			results <- store.SeedFindingRetester(t.Context(), "default")
		}()
	}
	close(start)
	for range workers {
		require.NoError(t, <-results)
	}
	a, err := store.GetAgentByKey(FindingRetestAgentKey)
	require.NoError(t, err)
	require.NotNil(t, a)
	versions, err := store.ListPromptVersions(a.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	var triggers int
	require.NoError(t, d.BunDB.DB.QueryRow(`SELECT count(*) FROM agent_triggers WHERE agent_key=$1`, a.Key).Scan(&triggers))
	require.Zero(t, triggers)
}

func TestAgentSettingsAndBindingCounts(t *testing.T) {
	d, _ := initTestDB(t)
	store := NewAgentStoreWithDB(d)
	a, err := store.CreateAgent("settings_test", "Settings", "")
	require.NoError(t, err)
	const prompt = "owner's ?0"
	require.NoError(t, store.SetAgentRunSeconds(a.Key, 37))
	require.NoError(t, store.SetAgentTriggerBehavior(a.Key, "parallel", "none", 0))
	require.NoError(t, store.SetAgentTaskTimeoutWrapup(a.Key, prompt, 3))
	require.Error(t, store.SetAgentRunSeconds("settings_\x00test", 42))
	got, err := store.GetAgentByKey(a.Key)
	require.NoError(t, err)
	require.Equal(t, 37, got.RunSecs)
	require.Equal(t, "parallel", got.TriggerRunMode)
	require.Equal(t, "none", got.TriggerMergeMode)
	require.Zero(t, got.TriggerMaxParallel)
	require.Equal(t, prompt, got.TaskTimeoutWrapupPrompt)
	require.Equal(t, 3, got.TaskTimeoutWrapupMaxTurns)
	_, err = d.BunDB.DB.Exec(`INSERT INTO agent_visibility(agent_id,resource_kind,resource_id,mcp_tool_name,enabled)
 VALUES ($1,'mcp',1,'a',true),($1,'mcp',1,'b',true),($1,'mcp',2,'c',false)`, a.ID)
	require.NoError(t, err)
	require.NoError(t, NewVisibilityStoreWithDB(d).SetAgentSkillVisibility(context.Background(), a.ID, []string{"one", "two"}))
	require.NoError(t, NewToolSeedStoreWithDB(d).SeedTool("settings_tool", "", []byte("{}"), []byte(`["settings_test"]`)))
	mcp, skills, tools, err := store.AgentBindingCounts()
	require.NoError(t, err)
	require.Equal(t, 1, mcp[a.ID])
	require.Equal(t, 2, skills[a.ID])
	require.Equal(t, 1, tools[a.Key])
}
