package server

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/db"
)

// taskInterceptRuleReq is the task-template creation form for task-level rules.
type taskInterceptRuleReq struct {
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"`
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
	Note    string `json:"note"`
}

// buildTaskInterceptRules validates task-template rules with the shared
// task-level normalizer and converts them to store inputs.
func buildTaskInterceptRules(reqs []taskInterceptRuleReq) ([]db.TaskInterceptRuleInput, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	out := make([]db.TaskInterceptRuleInput, 0, len(reqs))
	for _, rq := range reqs {
		rule, err := intercept.NormalizeTaskAssetRule(dto.TaskAssetInterceptRuleInput{
			Enabled: rq.Enabled, Action: rq.Action, Kind: rq.Kind, Pattern: rq.Pattern, Note: rq.Note,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, db.TaskInterceptRuleInput{
			Enabled: rule.Enabled, Action: rule.Action, Kind: rule.Kind, Pattern: rule.Pattern, Note: rule.Note,
		})
	}
	return out, nil
}
