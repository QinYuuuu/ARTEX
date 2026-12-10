package dto

// Company contains the public company fields, independent of persistence.
type Company struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	NKey      string  `json:"nkey"`
	Logo      *string `json:"logo,omitempty"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}
type CompanyScopeRule struct {
	ID        int64  `json:"id"`
	CompanyID int64  `json:"company_id"`
	Kind      string `json:"kind"`
	Domain    string `json:"domain,omitempty"`
	Net       string `json:"net,omitempty"`
	Value     string `json:"value,omitempty"`
	Raw       string `json:"raw"`
	Reason    string `json:"reason,omitempty"`
}
type CompanyWithScope struct {
	Company
	Scope      []CompanyScopeRule `json:"scope"`
	AssetCount int                `json:"asset_count"`
}
type CompanyDetail struct {
	Company Company            `json:"company"`
	Scope   []CompanyScopeRule `json:"scope"`
}
type CompanyScopeInput struct {
	Kind  string `json:"kind,omitempty"`
	Value string `json:"value"`
}
type CompanyCreate struct {
	Name  string
	Logo  string
	Scope []CompanyScopeInput
}
type CompanyCreateResult struct {
	ID      int64    `json:"id"`
	Created bool     `json:"created"`
	Added   int      `json:"scope_added"`
	Skipped int      `json:"scope_skipped"`
	Invalid int      `json:"scope_invalid"`
	Errors  []string `json:"scope_errors,omitempty"`
}
type CompanyScopeUpdate struct {
	Scope  []CompanyScopeInput
	Reason string
	Reset  bool
}
type CompanyScopeResult struct {
	Added    int      `json:"added"`
	Skipped  int      `json:"skipped"`
	Invalid  int      `json:"invalid"`
	Errors   []string `json:"errors,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}
