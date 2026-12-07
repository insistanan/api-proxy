package insights

import "embed"

//go:embed prompts/*.md
var promptFiles embed.FS

func promptText(name string) (string, error) {
	data, err := promptFiles.ReadFile("prompts/" + name + ".md")
	return string(data), err
}
