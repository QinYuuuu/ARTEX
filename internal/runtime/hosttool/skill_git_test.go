package hosttool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

type skillSourceStub struct {
	root     string
	status   dto.SkillSyncStatus
	startErr error
	pushFn   func(context.Context, dto.SkillChangeSet) (dto.SkillPushResult, error)
}

func (*skillSourceStub) Poll(context.Context)          {}
func (*skillSourceStub) Stop()                         {}
func (s *skillSourceStub) Start(context.Context) error { return s.startErr }
func (s *skillSourceStub) Root() string                { return s.root }
func (s *skillSourceStub) Status() dto.SkillSyncStatus { return s.status }
func (s *skillSourceStub) PushChanges(ctx context.Context, change dto.SkillChangeSet) (dto.SkillPushResult, error) {
	if s.pushFn != nil {
		return s.pushFn(ctx, change)
	}
	return dto.SkillPushResult{}, errors.New("push not configured")
}

func TestPushSkillToolKeepsPublicationSeparateFromSync(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprint(conflict), func(t *testing.T) {
			stub := &skillSourceStub{startErr: apperrors.ErrSkillSyncBusy}
			stub.pushFn = func(_ context.Context, c dto.SkillChangeSet) (dto.SkillPushResult, error) {
				if c.BaseCommit != "base" || len(c.Files) != 1 || c.Files[0].Path != "example/SKILL.md" {
					t.Fatalf("input lost: %+v", c)
				}
				if conflict {
					return dto.SkillPushResult{Conflict: true, DraftPath: "draft"}, errors.New("branch changed")
				}
				return dto.SkillPushResult{Published: true, Commit: "new"}, nil
			}
			s := Skills{Context: t.Context(), Sync: stub}
			res, err := s.toolPushSkillChanges().Call(t.Context(), json.RawMessage(`{"base_commit":"base","message":"change","files":[{"path":"example/SKILL.md","content":"new"}]}`), nil)
			if err != nil || res.IsError != conflict {
				t.Fatalf("result=%+v error=%v", res, err)
			}
			serialized, _ := json.Marshal(res)
			if conflict && !strings.Contains(string(serialized), "draft") {
				t.Fatal("conflict lost its draft receipt")
			}
		})
	}
}

func TestSkillGitSourceToolUsesOneSnapshot(t *testing.T) {
	s := Skills{Sync: &skillSourceStub{root: "newer-root", status: dto.SkillSyncStatus{SkillRoot: "captured-root", Current: &dto.SkillSnapshot{Commit: "captured-commit"}}}}
	result, err := s.toolGetSkillGitSource().Call(t.Context(), json.RawMessage(`{}`), nil)
	if err != nil || result.IsError {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	b, _ := json.Marshal(result)
	if !strings.Contains(string(b), "captured-root") || strings.Contains(string(b), "newer-root") {
		t.Fatal("commit and file root came from different snapshots")
	}
}
