package textpreview

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFirstLine(t *testing.T) {
	require.Equal(t, "中文", FirstLine("  中文\r下一行  ", 2))
	require.Equal(t, "中文…", FirstLine("  中文标题\n下一行", 2))
	require.Empty(t, FirstLine(" \t\n", 2))
}

func TestWithLength(t *testing.T) {
	require.Equal(t, "输入\n输出", WithLength("输入\n输出", 5))
	require.Equal(t, "输入…(已截断,共 5 字)", WithLength("输入\n输出", 2))
}
