package dto

// AgentVisibility is the complete MCP and Skill selection for an Agent.
type AgentVisibility struct {
	MCP   []int64  `json:"mcp"`
	Skill []string `json:"skill"`
}

type MCPVisibilityChange struct {
	AgentID    int64
	ResourceID int64
	Visible    bool
}

type SkillVisibilityChange struct {
	AgentID   int64
	SkillName string
	Visible   bool
}
