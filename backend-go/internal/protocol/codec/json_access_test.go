package codec

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAsMap(t *testing.T) {
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(`{"object":{"a":1},"array":[1],"text":"x","flag":true,"nil":null}`), &payload))

	object, ok := AsMap(payload["object"])
	require.True(t, ok)
	require.Equal(t, float64(1), object["a"])

	for _, key := range []string{"array", "text", "flag", "nil", "missing"} {
		_, ok := AsMap(payload[key])
		require.False(t, ok, key)
	}
	_, ok = AsMap(nil)
	require.False(t, ok)
}

func TestAsSlice(t *testing.T) {
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(`{"object":{},"array":[1,2],"nil":null}`), &payload))

	values, ok := AsSlice(payload["array"])
	require.True(t, ok)
	require.Len(t, values, 2)

	for _, key := range []string{"object", "nil", "missing"} {
		_, ok := AsSlice(payload[key])
		require.False(t, ok, key)
	}
}

func TestAsString(t *testing.T) {
	text, ok := AsString("hello")
	require.True(t, ok)
	require.Equal(t, "hello", text)

	for _, value := range []interface{}{nil, 1, true, []interface{}{}} {
		_, ok := AsString(value)
		require.False(t, ok)
	}
}

func TestFieldAccessors(t *testing.T) {
	var payload map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(`{"object":{"id":"x"},"array":[1],"text":"x","flag":true}`), &payload))

	object, ok := MapField(payload, "object")
	require.True(t, ok)
	require.Equal(t, "x", object["id"])

	array, ok := SliceField(payload, "array")
	require.True(t, ok)
	require.Len(t, array, 1)

	text, ok := StringField(payload, "text")
	require.True(t, ok)
	require.Equal(t, "x", text)

	flag, ok := BoolField(payload, "flag")
	require.True(t, ok)
	require.True(t, flag)

	_, ok = MapField(payload, "text")
	require.False(t, ok)
	_, ok = SliceField(payload, "object")
	require.False(t, ok)
	_, ok = StringField(payload, "array")
	require.False(t, ok)
	_, ok = BoolField(payload, "text")
	require.False(t, ok)
	_, ok = MapField(nil, "object")
	require.False(t, ok)
}
