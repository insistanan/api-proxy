package codec

import (
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMustMarshal(t *testing.T) {
	t.Run("valid values", func(t *testing.T) {
		got := string(MustMarshal(map[string]string{"b": "2", "a": "1"}))
		require.False(t, got != `{"a":"1","b":"2"}`, "MustMarshal = %s, want %s", got, `{"a":"1","b":"2"}`)
		gotSlice := string(MustMarshal([]string{"hello", "世界"}))
		require.False(t, gotSlice != `["hello","世界"]`, "MustMarshal slice = %s", gotSlice)
	})

	t.Run("panics on unserializable input", func(t *testing.T) {
		cases := []struct {
			name string
			val  interface{}
		}{
			{"func", func() {}},
			{"chan", make(chan int)},
			{"NaN", math.NaN()},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer func() {
					r := recover()
					require.Falsef(t, r == nil, "expected panic for %s", tc.name)
					msg, ok := r.(string)
					require.False(t, !ok || !strings.HasPrefix(msg, "codec.MustMarshal: "), "unexpected panic value: %#v", r)
				}()
				_ = MustMarshal(tc.val)
			})
		}
	})
}

func TestMustMarshalIndent(t *testing.T) {
	got := string(MustMarshalIndent(map[string]int{"a": 1}, "", "  "))
	want := "{\n  \"a\": 1\n}"
	require.False(t, got != want, "MustMarshalIndent = %q, want %q", got, want)

	defer func() {
		r := recover()
		require.False(t, r == nil, "expected panic for unserializable input")
		msg, ok := r.(string)
		require.False(t, !ok || !strings.HasPrefix(msg, "codec.MustMarshalIndent: "), "unexpected panic value: %#v", r)
	}()
	_ = MustMarshalIndent(make(chan int), "", "  ")
}
