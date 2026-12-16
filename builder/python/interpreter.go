package python

import (
	"log/slog"
	"strings"

	"github.com/Autumn-27/artex/db"
)

const InterpreterSetting = "python_interpreter"

// Interpreter resolves and seeds the configured script interpreter.
type Interpreter interface {
	Resolve() string
	Seed()
}

type interpreter struct {
	settings db.SettingsStore
	detect   func() string
}

func NewInterpreter() Interpreter {
	return &interpreter{settings: db.NewSettingsStore(), detect: Detect}
}

func (i *interpreter) configured() string {
	if i.settings != nil {
		if value, ok, _ := i.settings.GetSetting(InterpreterSetting); ok {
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
		_ = i.settings.SetSetting(InterpreterSetting, path)
		slog.Info("detected Python interpreter", "path", path)
	}
}
