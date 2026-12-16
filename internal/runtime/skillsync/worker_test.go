package skillsync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mock_gitclient "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/builder/gitclient"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

var _ gitclient.Client = (*mock_gitclient.MockClient)(nil)

func TestStopCancelsAndWaitsForActiveSync(t *testing.T) {
	c := dto.SkillGitSource{URL: "https://example.invalid/skills.git", Branch: "main", IntervalSeconds: 60}
	client := mock_gitclient.NewMockClient(t)

	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	client.EXPECT().Run(mock.Anything, c.URL, "", "", mock.Anything).RunAndReturn(
		func(ctx context.Context, _, _, _ string, _ ...string) (string, error) {
			close(entered)
			<-ctx.Done()
			close(cancelled)
			<-release
			return "", ctx.Err()
		}).Once()
	s, err := newWorker(t.TempDir(), func() (dto.SkillGitSource, error) { return c, nil }, client)
	require.NoError(t, err)
	owner := &source{ctx: t.Context(), worker: s}
	require.NoError(t, owner.Begin(c))
	<-entered
	done := make(chan struct{})
	go func() { owner.Stop(); close(done) }()
	<-cancelled
	select {
	case <-done:
		t.Fatal("Stop returned while Git still held its workspace")
	default:
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not join synchronization")
	}
	require.False(t, owner.Snapshot().Running)
	require.ErrorIs(t, owner.Begin(c), context.Canceled)
	owner.Stop()
}

func TestSyncGitFailurePreservesSnapshot(t *testing.T) {
	for _, stage := range []string{"ls-remote", "clone", "rev-parse", "ls-tree", "checkout"} {
		t.Run(stage, func(t *testing.T) {
			c := dto.SkillGitSource{URL: "https://example.invalid/skills.git", Branch: "main", TokenEnv: "READ_TOKEN", IntervalSeconds: 60}
			client := mock_gitclient.NewMockClient(t)
			s, err := newWorker(t.TempDir(), func() (dto.SkillGitSource, error) { return c, nil }, client)
			if err != nil {
				t.Fatal(err)
			}
			old := &dto.SkillSnapshot{URL: c.URL, Branch: c.Branch, Commit: strings.Repeat("a", 40), Directory: "snapshot-old"}
			require.NoError(t, s.state.publish(*old, nil))
			failure := errors.New("Git unavailable")
			head := strings.Repeat("b", 40)
			commands := [][]string{
				{"ls-remote", "--exit-code", "--heads", c.URL, "refs/heads/main"},
				{"clone", "--depth=1", "--single-branch", "--no-checkout", "--branch", "main", "--", c.URL},
				{"rev-parse", "HEAD"}, {"ls-tree", "-rz", "HEAD"}, {"checkout", "--detach", "HEAD"},
			}
			for _, args := range commands {
				var want any = args
				if args[0] == "clone" {
					want = mock.MatchedBy(func(actual []string) bool {
						return len(actual) == 9 && strings.Join(actual[:8], " ") == strings.Join(args, " ") && filepath.Dir(actual[8]) == s.cacheDir()
					})
				}
				call := client.EXPECT().Run(mock.Anything, c.URL, c.TokenEnv, mock.Anything, want).Once()
				if args[0] == stage {
					call.Return("", failure)
					break
				}
				output := ""
				switch args[0] {
				case "ls-remote":
					output = head + "\trefs/heads/main\n"
				case "rev-parse":
					output = head + "\n"
				case "ls-tree":
					output = "100644 blob " + head + "\texample/SKILL.md\x00"
				}
				call.Return(output, nil)
			}
			if err := s.sync(t.Context(), c); !errors.Is(err, failure) {
				t.Fatalf("lost Git error: %v", err)
			}
			if current := s.state.Snapshot().Current; current == nil || *current != *old {
				t.Fatal("failed sync replaced current snapshot")
			}
			entries, err := os.ReadDir(s.cacheDir())
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatal("failed sync retained incomplete snapshot")
			}
		})
	}
}
