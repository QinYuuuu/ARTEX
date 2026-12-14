package agent

import (
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestMessageWithAttachmentsPreservesManifest(t *testing.T) {
	base := t.TempDir()
	message := "message\nwith formatting"
	attachments := []dto.ChatAttachment{
		{Path: "uploads/a.txt", Size: 12},
		{Path: "uploads/b.txt", Size: 1536},
		{Path: "uploads/c.txt", Size: 2 << 20},
	}
	want := message + "\n\n【用户上传的附件】(绝对路径，需要时用 Read/Bash 查看)：" +
		"\n- " + filepath.Join(base, "uploads/a.txt") + "（12 B）" +
		"\n- " + filepath.Join(base, "uploads/b.txt") + "（1.5 KB）" +
		"\n- " + filepath.Join(base, "uploads/c.txt") + "（2.0 MB）"
	require.Equal(t, want, MessageWithAttachments(message, attachments, base))
	require.Equal(t, message, MessageWithAttachments(message, nil, base))
	require.Equal(t, message, MessageWithAttachments(message, []dto.ChatAttachment{}, base))
	require.Equal(t, "uploads/a.txt", attachments[0].Path)
}
