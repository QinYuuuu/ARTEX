package hosttool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/skills"
)

func TestSkillTools(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	s := Skills{Files: files}
	files.EXPECT().Stat("my-skill").Return(os.ErrNotExist).Once()
	files.EXPECT().Create("my-skill", []byte("---\nname: my-skill\ndescription: does X\n---\n## do\n1. a")).Return(nil).Once()
	in, _ := json.Marshal(map[string]any{
		"name": "my-skill", "description": "does X", "instructions": "## do\n1. a",
	})
	res, err := s.toolCreateSkill().Call(context.Background(), in, nil)
	if err != nil || res.IsError {
		t.Fatalf("create_skill: err=%v result=%+v", err, res)
	}
	files.EXPECT().Stat("my-skill").Return(nil).Once()
	if r, _ := s.toolCreateSkill().Call(context.Background(), in, nil); !r.IsError {
		t.Fatal("duplicate create should error")
	}

	// invalid name rejected.
	bad, _ := json.Marshal(map[string]any{"name": "Bad Name", "description": "x"})
	if r, _ := s.toolCreateSkill().Call(context.Background(), bad, nil); !r.IsError {
		t.Fatal("invalid skill name should error")
	}

	files.EXPECT().Stat("my-skill").Return(nil).Twice()
	files.EXPECT().Mkdir(filepath.Join("my-skill", "scripts")).Return(nil).Once()
	files.EXPECT().Write(filepath.Join("my-skill", "scripts", "run.py"), []byte("print(1)")).Return(nil).Once()
	up, _ := json.Marshal(map[string]any{"name": "my-skill", "file": "scripts/run.py", "content": "print(1)"})
	if r, err := s.toolUpdateSkillFile().Call(context.Background(), up, nil); err != nil || r.IsError {
		t.Fatalf("update_skill_file: err=%v result=%+v", err, r)
	}
	evil, _ := json.Marshal(map[string]any{"name": "my-skill", "file": "../escape.txt", "content": "x"})
	if r, _ := s.toolUpdateSkillFile().Call(context.Background(), evil, nil); !r.IsError {
		t.Fatal("path traversal should be rejected")
	}
}
