package metrics

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAttemptLogPreservesFlatLogContracts(t *testing.T) {
	// 既有落盘记录不带嵌套对象；渠道接口即使没有地址也须输出地址与掩码。
	const stored = `{"requestId":"r","attemptId":"a","status":"completed","inputTotalTokens":42,"cacheCreation5mTokens":7,"entry":"chat"}`
	var entry RequestLogEntry
	require.NoError(t, json.Unmarshal([]byte(stored), &entry))
	require.Equal(t, int64(42), entry.InputTotalTokens)
	require.Equal(t, 7, entry.CacheCreation5mTokens)
	for _, item := range []struct {
		value   any
		channel bool
	}{{entry, false}, {ChannelLog{AttemptLog: entry.AttemptLog}, true}} {
		raw, err := json.Marshal(item.value)
		require.NoError(t, err)
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(raw, &fields))
		require.JSONEq(t, `"a"`, string(fields["attemptId"]))
		require.JSONEq(t, "42", string(fields["inputTotalTokens"]))
		require.NotContains(t, fields, "AttemptLog")
		for _, name := range []string{"baseUrl", "keyMask"} {
			value, exists := fields[name]
			require.Equal(t, item.channel, exists, name)
			if exists {
				require.JSONEq(t, `""`, string(value))
			}
		}
	}
}
