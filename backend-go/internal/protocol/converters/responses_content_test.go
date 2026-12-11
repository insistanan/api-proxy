package converters

import (
	"reflect"
	"testing"

	"github.com/tidwall/gjson"
)

func TestResponsesChatContentPreservesTextAndImageOrder(t *testing.T) {
	content := gjson.Parse(`[{"type":"input_text","text":"before"},{"type":"input_image","image_url":"https://example.test/image.png"},{"type":"input_text","text":"after"}]`)
	want := []map[string]interface{}{
		{"type": "text", "text": "before"},
		{"type": "image_url", "image_url": map[string]interface{}{"url": "https://example.test/image.png"}},
		{"type": "text", "text": "after"},
	}
	if got := convertResponsesContentArrayToOpenAIContent(content); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	text := gjson.Parse(`[{"type":"input_text","text":"a"},{"type":"input_text","text":"b"}]`)
	if got := convertResponsesContentArrayToOpenAIContent(text); got != "ab" {
		t.Fatalf("got %#v, want joined text", got)
	}
}
