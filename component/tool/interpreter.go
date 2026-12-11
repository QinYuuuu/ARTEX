package tool

import (
	"log/slog"
	"strings"

	"github.com/Autumn-27/artex/builder/python"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

type interpreter struct {
	settings db.SettingsStore
	detect   func() string
}

func NewInterpreter() component.PythonInterpreter {
	return &interpreter{settings: db.NewSettingsStore(), detect: python.Detect}
}

func (i *interpreter) configured() string {
	if i.settings != nil {
		if value, ok, _ := i.settings.GetSetting(pythonSetting); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// Resolve preserves user configuration before falling back to live detection.
func (i *interpreter) Resolve() string {
	if path := i.configured(); path != "" {
		return path
	}
	return i.detect()
}

// Seed never overwrites an interpreter explicitly selected by the user.
func (i *interpreter) Seed() {
	if i.settings == nil || i.configured() != "" {
		return
	}
	if path := i.detect(); path != "" {
		_ = i.settings.SetSetting(pythonSetting, path)
		slog.Info("detected Python interpreter", "path", path)
	}
}
