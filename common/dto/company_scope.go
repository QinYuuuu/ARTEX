package dto

import (
	"encoding/json"
	"fmt"
)

// CompanyScopeInputs accepts both strings and structured {kind,value} entries.
// Task asset registration and company management share this wire format.
type CompanyScopeInputs []CompanyScopeInput

func (items *CompanyScopeInputs) UnmarshalJSON(data []byte) error {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(data, &rawItems); err != nil {
		return err
	}
	out := make([]CompanyScopeInput, 0, len(rawItems))
	for i, raw := range rawItems {
		var legacy string
		if err := json.Unmarshal(raw, &legacy); err == nil {
			out = append(out, CompanyScopeInput{Value: legacy})
			continue
		}
		var structured CompanyScopeInput
		if err := json.Unmarshal(raw, &structured); err != nil {
			return fmt.Errorf("scope[%d] must be a string or {kind,value}", i)
		}
		out = append(out, structured)
	}
	*items = out
	return nil
}

// ParsedScope is one parsed asset-scope entry. Its kind selects Domain, Net, or Value.
type ParsedScope struct {
	Kind   string // "domain" | "ip" | "cidr" | "icp" | "keyword"
	Domain string // normalized domain (kind=domain)
	Net    string // normalized CIDR, single IP as /32 or /128 (kind=ip|cidr)
	Value  string // normalized text (kind=icp|keyword)
	Raw    string // original input line
}
