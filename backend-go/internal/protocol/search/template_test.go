package search

import (
	"strings"
	"testing"
)

func TestCustomResponseContract(t *testing.T) {
	const raw = `{"version":1,"search":{"method":"POST","path":"/find","body":{"q":"{{query}}","options":{"size":"{{limit}}"}},"response":{"mode":"raw","items":"data.hits"}}}`
	q := Query{Query: "example", Operation: "search", Limit: 2}
	if err := q.Validate("custom", raw, 5, 256); err != nil {
		t.Fatal(err)
	}
	op, err := q.Build("custom", raw)
	if err != nil {
		t.Fatal(err)
	}
	if op.Body["options"].(map[string]any)["size"] != 2 {
		t.Fatal(op.Body)
	}
	data := map[string]any{"data": map[string]any{"hits": "public", "note": "private"}}
	out, err := Convert("custom", q, op.Response, data)
	if err != nil || out["raw"] != "public" || out["truncated"] != false {
		t.Fatal(out, err)
	}
	standard := strings.Replace(raw, `"mode":"raw"`, `"title":"name","url":"link"`, 1)
	op, err = q.Build("custom", standard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Convert("custom", q, op.Response, data); err == nil {
		t.Fatal("malformed results must not fall back to raw mode")
	}
	data["data"] = map[string]any{"hits": []any{}}
	out, err = Convert("custom", q, op.Response, data)
	if err != nil || len(out["results"].([]Result)) != 0 {
		t.Fatal(out, err)
	}
	for _, bad := range []string{strings.Replace(raw, "/find", "https://example.org", 1), strings.Replace(raw, "{{query}}", "{{invalid}}", 1)} {
		if _, err := q.Build("custom", bad); err == nil {
			t.Fatal("invalid template accepted")
		}
	}
}
