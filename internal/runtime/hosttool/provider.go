package hosttool

import (
	"log"

	actool "github.com/Autumn-27/norma/tool"
)

// Provider creates fresh tools for each run without owning the shared resources.
type Provider struct {
	Traffic  Traffic
	Tasks    Tasks
	Findings Findings
	Retests  Retests
	Skills   Skills
	Platform Platform
	Runner   CustomRunner
}

// Tools reads the live capture setting and custom definitions on every run.
func (p *Provider) Tools() ([]actool.CoreTool, map[string][]string) {
	var tools []actool.CoreTool
	proxy := p.Runner.Proxy
	if p.Traffic.Queries != nil && proxy.Settings.RuntimeSnapshot().TrafficCapture {
		tools = p.Traffic.Tools()
	}
	tools = append(tools, p.Tasks.Tools()...)
	tools = append(tools, p.Findings.Tools()...)
	tools = append(tools, p.Retests.Tools()...)
	tools = append(tools, p.Skills.Tools()...)
	tools = append(tools, p.Platform.Tools()...)
	custom, deferred, err := p.Runner.Tools(p.Platform.Catalog)
	if err != nil {
		log.Printf("[custom-tool] 加载失败: %v", err)
		return tools, nil
	}
	return append(tools, custom...), deferred
}
