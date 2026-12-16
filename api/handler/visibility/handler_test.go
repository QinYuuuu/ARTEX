package visibility

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestMutationProtocol(t *testing.T) {
	for _, skill := range []bool{false, true} {
		for _, tc := range []struct {
			name, body string
			status     int
		}{
			{"empty", "", 400}, {"malformed", "{", 400},
			{"numeric agent ID", `{"agent_id":7}`, 400},
			{"string agent ID", `{"agent_id":"7","resource_id":9,"skill_name":"123","visible":true} {}`, 200},
			{"omitted fields", `{}`, 200},
		} {
			t.Run(tc.name+map[bool]string{false: "/mcp", true: "/skill"}[skill], func(t *testing.T) {
				c := mocks.NewMockAgentConfigs(t)
				h := &Handler{agents: c}
				c.EXPECT().Ready(mock.Anything).Return(nil).Once()
				if tc.status == 200 {
					var agentID, resourceID int64
					var name string
					on := tc.name == "string agent ID"
					if on {
						agentID, resourceID, name = 7, 9, "123"
					}
					if skill {
						c.EXPECT().SetSkillVisibility(mock.Anything, dto.SkillVisibilityChange{AgentID: agentID, SkillName: name, Visible: on}).Return(nil).Once()
					} else {
						c.EXPECT().SetMCPVisibility(mock.Anything, dto.MCPVisibilityChange{AgentID: agentID, ResourceID: resourceID, Visible: on}).Return(nil).Once()
					}
				}
				w := httptest.NewRecorder()
				r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
				if skill {
					h.SetSkill(w, r)
				} else {
					h.SetMCP(w, r)
				}
				require.Equal(t, tc.status, w.Code)
				if tc.status == 200 {
					require.JSONEq(t, `{"ok":true}`, w.Body.String())
				}
				if tc.name == "empty" {
					require.JSONEq(t, `{"error":"EOF"}`, w.Body.String())
				}
			})
		}
	}
	// Resource IDs remain JSON numbers, unlike the Agent ID.
	c := mocks.NewMockAgentConfigs(t)
	c.EXPECT().Ready(mock.Anything).Return(nil).Once()
	w := httptest.NewRecorder()
	(&Handler{agents: c}).SetMCP(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"resource_id":"9"}`)))
	require.Equal(t, 400, w.Code)
}

func TestAvailabilityAndAgentLookupBeforeDecoding(t *testing.T) {
	for _, method := range []string{"mcp", "skill", "agent"} {
		for _, tc := range []struct {
			err    error
			status int
		}{
			{apperrors.New(apperrors.Unavailable, "offline"), 503},
			{apperrors.New(apperrors.NotFound, "agent not found"), 404},
			{errors.New("storage failure"), 500},
		} {
			c := mocks.NewMockAgentConfigs(t)
			h := &Handler{agents: c}
			if method == "agent" {
				c.EXPECT().PrepareAgentVisibility(mock.Anything, "missing").Return(int64(0), tc.err).Once()
			} else {
				c.EXPECT().Ready(mock.Anything).Return(tc.err).Once()
			}
			r := httptest.NewRequest("POST", "/", strings.NewReader("{"))
			r.SetPathValue("key", "missing")
			w := httptest.NewRecorder()
			switch method {
			case "mcp":
				h.SetMCP(w, r)
			case "skill":
				h.SetSkill(w, r)
			default:
				h.SetAgent(w, r)
			}
			require.Equal(t, tc.status, w.Code)
		}
	}
}

func TestReadPathsAndResponseShapes(t *testing.T) {
	for _, tc := range []struct {
		path string
		id   int64
	}{
		{"9", 9}, {"bad", 0}, {"-1", -1}, {"999999999999999999999999", math.MaxInt64},
	} {
		c := mocks.NewMockAgentConfigs(t)
		h := &Handler{agents: c}
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", tc.path)
		c.EXPECT().MCPVisibility(r.Context(), tc.id).Return([]string{}, nil).Once()
		w := httptest.NewRecorder()
		h.MCP(w, r)
		require.JSONEq(t, `{"agents":[]}`, w.Body.String())
	}
	c := mocks.NewMockAgentConfigs(t)
	h := &Handler{agents: c}
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("name", "123")
	c.EXPECT().SkillVisibility(r.Context(), "123").Return([]string{"9007199254740993"}, nil).Once()
	w := httptest.NewRecorder()
	h.Skill(w, r)
	require.JSONEq(t, `{"agents":["9007199254740993"]}`, w.Body.String())
	r.SetPathValue("key", "planner")
	c.EXPECT().PrepareAgentVisibility(r.Context(), "planner").Return(int64(7), nil).Once()
	c.EXPECT().AgentVisibility(r.Context(), int64(7)).Return(dto.AgentVisibility{Skill: []string{}}, nil).Once()
	w = httptest.NewRecorder()
	h.Agent(w, r)
	require.JSONEq(t, `{"mcp":null,"skill":[]}`, w.Body.String())
	c.EXPECT().MCPVisibility(mock.Anything, int64(0)).Return(nil, errors.New("read failed")).Once()
	w = httptest.NewRecorder()
	h.MCP(w, r)
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"error":"read failed"}`, w.Body.String())
}

func TestAgentReplacementProtocol(t *testing.T) {
	for _, body := range []string{`{"mcp":[1,2],"skill":["123","demo"]}`, `{}`, `{"skill":[123]}`} {
		c := mocks.NewMockAgentConfigs(t)
		h := &Handler{agents: c}
		r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body))
		r.SetPathValue("key", "planner")
		c.EXPECT().PrepareAgentVisibility(r.Context(), "planner").Return(int64(7), nil).Once()
		status := 200
		if body == `{"skill":[123]}` {
			status = 400
		} else {
			in := dto.AgentVisibility{}
			if body != `{}` {
				in = dto.AgentVisibility{MCP: []int64{1, 2}, Skill: []string{"123", "demo"}}
			}
			c.EXPECT().SetAgentVisibility(r.Context(), int64(7), in).Return(nil).Once()
		}
		w := httptest.NewRecorder()
		h.SetAgent(w, r)
		require.Equal(t, status, w.Code)
	}
}
