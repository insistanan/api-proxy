package insights

import (
	"embed"
	"strings"
)

//go:embed prompts/*.md
var promptFiles embed.FS

//go:embed prompts/json_output.md
var jsonOutputContract string

type reviewBatchOutput struct {
	ReviewContent
	ContextNote string `json:"context_note"`
}

type reviewAuditDecision struct {
	Keep []int `json:"keep"`
}

func promptText(name string) (string, error) {
	data, err := promptFiles.ReadFile("prompts/" + name + ".md")
	return strings.ReplaceAll(string(data), "{{json_output}}", jsonOutputContract), err
}
