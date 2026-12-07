package history

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshot_LargeEncryptedHistoryPreservesReadableMessages(t *testing.T) {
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
	snapshot, err := service.ReadSnapshot(context.Background(), "key", "")
	require.NoError(t, err)
	require.Len(t, snapshot.Messages, 66)
	require.Equal(t, "完整的末条输入", messageText(snapshot.Messages[65]))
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
