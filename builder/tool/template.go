package tool

import (
	"encoding/json"
	"fmt"
	"strings"
)

// RenderCommand quotes each substituted argument for the shell.
func RenderCommand(command string, params map[string]any) string {
	return renderTemplate(command, params, shellQuote)
}

// ScriptInput passes all parameters on stdin and mirrors only scalars in the environment.
func ScriptInput(params map[string]any) ([]byte, []string) {
	input, _ := json.Marshal(params)
	var env []string
	for k, v := range params {
		if value, ok := scalarStr(v); ok {
			env = append(env, "TOOL_"+strings.ToUpper(k)+"="+value)
		}
	}
	return input, env
}

func identity(s string) string { return s }

// shellQuote single-quotes a value for safe shell interpolation.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// renderTemplate replaces {name} placeholders with each param's rendered value.
func renderTemplate(tmpl string, params map[string]any, quote func(string) string) string {
	out := tmpl
	for k, v := range params {
		out = strings.ReplaceAll(out, "{"+k+"}", quote(valToStr(v)))
	}
	return out
}

// valToStr renders a param value: scalars as-is, arrays/objects as compact JSON.
func valToStr(v any) string {
	if sv, ok := scalarStr(v); ok {
		return sv
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// scalarStr returns (string, true) for scalar values, ("", false) for arrays/objects.
func scalarStr(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return fmt.Sprintf("%t", x), true
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x)), true
		}
		return fmt.Sprintf("%g", x), true
	case nil:
		return "", true
	default:
		return "", false
	}
}
