package skills

import "testing"

func TestSkillNameFromFrontmatterQuoted(t *testing.T) {
	got := NameFromFrontmatter([]byte("---\nname: \"中文技能\"\ndescription: x\n---\n"))
	if got != "中文技能" {
		t.Fatalf("name = %q, want 中文技能", got)
	}
}
