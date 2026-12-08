package history

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReader_LargeEncryptedHistoryPreservesReadableMessages(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	file, err := os.Create(path)
	require.NoError(t, err)
	line := `{"type":"response_item","payload":{"type":"reasoning","encrypted_content":"` + strings.Repeat("a", 1<<20) + `"}}` + "\n"
	for range 65 {
		_, err := file.WriteString(line)
		require.NoError(t, err)
	}
	_, err = file.WriteString(`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"完整的末条输入"}]}}` + "\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	service := New()
	service.sessions["key"] = Session{Key: "key", Agent: "codex", Source: path, root: root}
	loaded, err := service.load(context.Background(), "key")
	require.NoError(t, err)
	require.Len(t, loaded.messages, 66)
	require.Equal(t, "完整的末条输入", messageText(loaded.messages[65]))
	_, err = service.ReadSnapshot(context.Background(), "key", "")
	require.ErrorIs(t, err, ErrSessionTooLarge)
}

func TestSnapshot_OversizedFileIsNotParsedAndCanShrink(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	require.NoError(t, os.WriteFile(path, []byte("invalid\n"), 0600))
	require.NoError(t, os.Truncate(path, maxSourceBytes+1))
	service := New()
	service.sessions["key"] = Session{Key: "key", Agent: "codex", Source: path, root: root}
	for range 2 {
		snapshot, err := service.ReadSnapshot(context.Background(), "key", "")
		require.ErrorIs(t, err, ErrSessionTooLarge, "应在解析无效正文之前跳过超大文件")
		require.Empty(t, snapshot.Messages)
	}
	require.Empty(t, service.readFailures)
	require.Empty(t, service.cache)
	require.NoError(t, os.WriteFile(path, []byte("{\"type\":\"turn_context\",\"payload\":{}}\n"), 0600))
	_, err := service.ReadSnapshot(context.Background(), "key", "")
	require.NoError(t, err)
}

func TestSnapshot_ReadFailureIsRetainedUntilRevisionChanges(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	require.NoError(t, os.WriteFile(path, []byte("invalid\n"), 0600))
	service := New()
	service.sessions["key"] = Session{Key: "key", Agent: "codex", Source: path, root: root}
	_, first := service.ReadSnapshot(context.Background(), "key", "")
	require.Error(t, first)
	_, repeated := service.ReadSnapshot(context.Background(), "key", "")
	require.Same(t, first, repeated)
	require.Len(t, service.readFailures, 1)
	require.NoError(t, os.WriteFile(path, []byte("{\"type\":\"turn_context\",\"payload\":{}}\n"), 0600))
	_, err := service.ReadSnapshot(context.Background(), "key", "")
	require.NoError(t, err)
	require.Empty(t, service.readFailures)
}
