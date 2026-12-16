package hosttool

import (
	"log"

	actool "github.com/Autumn-27/norma/tool"
)

// Provider creates fresh tools for each run without owning the shared resources.
type Provider struct {
	traffic  Traffic
	tasks    Tasks
	findings Findings
	retests  Retests
	skills   Skills
	platform Platform
	runner   CustomRunner
}

// Tools reads the live capture setting and custom definitions on every run.
func (p *Provider) Tools() ([]actool.CoreTool, map[string][]string) {
	var tools []actool.CoreTool
	proxy := p.runner.Proxy
	if p.traffic.Queries != nil && proxy.Settings.RuntimeSnapshot().TrafficCapture {
		tools = p.traffic.Tools()
	}
	tools = append(tools, p.tasks.Tools()...)
	tools = append(tools, p.findings.Tools()...)
	tools = append(tools, p.retests.Tools()...)
	tools = append(tools, p.skills.Tools()...)
	tools = append(tools, p.platform.Tools()...)
	custom, deferred, err := p.runner.Tools(p.platform.Catalog)
	if err != nil {
		log.Printf("[custom-tool] 加载失败: %v", err)
		return tools, nil
	}
	return append(tools, custom...), deferred
}
