package dto

import "time"

// TaskTemplate is a reusable task preset, independent of persistence records.
type TaskTemplate struct {
	ID             int64                         `json:"id"`
	Name           string                        `json:"name"`
	Description    string                        `json:"description"`
	Goal           string                        `json:"goal"`
	CategoryID     *int64                        `json:"category_id"`
	InterceptRules []TaskAssetInterceptRuleInput `json:"intercept_rules"`
	CreatedAt      time.Time                     `json:"created_at"`
	UpdatedAt      time.Time                     `json:"updated_at"`
}

type TaskTemplateInput struct {
	Name           string
	Description    string
	Goal           string
	CategoryID     *int64
	InterceptRules []TaskAssetInterceptRuleInput
}

// TaskTemplatePatch distinguishes unchanged fields from explicitly cleared
// category/rules. Null text fields retain the existing value.
type TaskTemplatePatch struct {
	Name              *string
	Description       *string
	Goal              *string
	CategoryID        *int64
	SetCategoryID     bool
	InterceptRules    []TaskAssetInterceptRuleInput
	SetInterceptRules bool
}
