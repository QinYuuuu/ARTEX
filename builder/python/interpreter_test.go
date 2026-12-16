package python

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestConfiguredInterpreterTakesPrecedence(t *testing.T) {
	settings := mockdb.NewMockSettingsStore(t)
	settings.EXPECT().GetSetting("python_interpreter").Return(" /custom/python ", true, nil).Twice()
	i := &interpreter{settings: settings, detect: func() string {
		t.Fatal("configured interpreter should skip detection")
		return ""
	}}
	require.Equal(t, "/custom/python", i.Resolve())
	i.Seed()
}

func TestInterpreterFallbackAndSeed(t *testing.T) {
	settings := mockdb.NewMockSettingsStore(t)
	i := &interpreter{settings: settings, detect: func() string { return "/detected/python" }}
	settings.EXPECT().GetSetting(InterpreterSetting).Return("", false, errors.New("unavailable")).Once()
	require.Equal(t, "/detected/python", i.Resolve())

	settings.EXPECT().GetSetting(InterpreterSetting).Return("  ", true, nil).Once()
	settings.EXPECT().SetSetting(InterpreterSetting, "/detected/python").Return(nil).Once()
	i.Seed()

	settings.EXPECT().GetSetting(InterpreterSetting).Return("", false, nil).Once()
	i.detect = func() string { return "" }
	i.Seed()
}

func TestInterpreterWithoutSettings(t *testing.T) {
	i := &interpreter{detect: func() string { return "/detected/python" }}
	require.Equal(t, "/detected/python", i.Resolve())
	i.detect = nil
	i.Seed()
}
