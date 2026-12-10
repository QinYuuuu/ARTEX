package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/common/contracts"
	"github.com/Autumn-27/artex/component/skillsync"
)

type skillSourceStub struct {
	root     string
	status   contracts.SkillSyncStatus
	startErr error
	pushFn   func(context.Context, contracts.SkillChangeSet) (contracts.SkillPushResult, error)
}

func (*skillSourceStub) Run(context.Context)                 {}
func (s *skillSourceStub) Start(context.Context) error       { return s.startErr }
func (s *skillSourceStub) Root() string                      { return s.root }
func (s *skillSourceStub) Status() contracts.SkillSyncStatus { return s.status }
func (s *skillSourceStub) PushChanges(ctx context.Context, change contracts.SkillChangeSet) (contracts.SkillPushResult, error) {
	if s.pushFn != nil {
		return s.pushFn(ctx, change)
	}
	return contracts.SkillPushResult{}, errors.New("push not configured")
}

func TestPushSkillToolKeepsPublicationSeparateFromSync(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprint(conflict), func(t *testing.T) {
			stub := &skillSourceStub{startErr: skillsync.ErrBusy}
			stub.pushFn = func(_ context.Context, c contracts.SkillChangeSet) (contracts.SkillPushResult, error) {
				if c.BaseCommit != "base" || len(c.Files) != 1 || c.Files[0].Path != "example/SKILL.md" {
					t.Fatalf("input lost: %+v", c)
				}
				if conflict {
					return contracts.SkillPushResult{Conflict: true, DraftPath: "draft"}, skillsync.ErrConflict
				}
				return contracts.SkillPushResult{Published: true, Commit: "new"}, nil
			}
			s := &Server{ctx: t.Context(), skillSync: stub}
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
	s := &Server{skillSync: &skillSourceStub{root: "newer-root", status: contracts.SkillSyncStatus{SkillRoot: "captured-root", Current: &contracts.SkillSnapshot{Commit: "captured-commit"}}}}
	result, err := s.toolGetSkillGitSource().Call(t.Context(), json.RawMessage(`{}`), nil)
	if err != nil || result.IsError {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	b, _ := json.Marshal(result)
	if !strings.Contains(string(b), "captured-root") || strings.Contains(string(b), "newer-root") {
		t.Fatal("commit and file root came from different snapshots")
	}
}

func TestSkillGitManagedWritesAndReads(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "example"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "example", "SKILL.md"), []byte("snapshot content"), 0644); err != nil {
		t.Fatal(err)
	}
	s := &Server{skillDir: t.TempDir(), skillSync: &skillSourceStub{root: root, status: contracts.SkillSyncStatus{Managed: true}}}
	for name, handler := range map[string]http.HandlerFunc{
		"create": s.fsCreateSkill, "upload": s.fsUploadSkill, "delete": s.fsDeleteSkill,
		"meta": s.fsUpdateSkillMeta, "write": s.fsWriteFile, "mkdir": s.fsCreateDir, "deletePath": s.fsDeletePath,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest("POST", "/", nil))
			if w.Code != 409 {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
	for _, tool := range []struct {
		name  string
		input string
	}{
		{"create", `{"name":"new","description":"x"}`},
		{"update", `{"name":"example","content":"overwrite"}`},
	} {
		var failed bool
		if tool.name == "create" {
			result, _ := s.toolCreateSkill().Call(t.Context(), json.RawMessage(tool.input), nil)
			failed = result.IsError
		} else {
			result, _ := s.toolUpdateSkillFile().Call(t.Context(), json.RawMessage(tool.input), nil)
			failed = result.IsError
		}
		if !failed {
			t.Fatalf("%s allowed managed write", tool.name)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("name", "example")
	r.SetPathValue("file", "SKILL.md")
	w := httptest.NewRecorder()
	s.fsReadFile(w, r)
	var result struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || w.Code != 200 || result.Content != "snapshot content" {
		t.Fatalf("read=%s", w.Body.String())
	}
}

func TestSkillGitSyncHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
	}{{"accepted", nil, 202}, {"busy", skillsync.ErrBusy, 409}} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{ctx: t.Context(), skillSync: &skillSourceStub{startErr: tc.err}}
			w := httptest.NewRecorder()
			s.skillGitSync(w, httptest.NewRequest("POST", "/", nil))
			if w.Code != tc.code {
				t.Fatalf("code=%d", w.Code)
			}
		})
	}
}
