package insights

import "embed"

//go:embed prompts/*.txt
var promptFiles embed.FS

func promptText(name string) (string, error) {
	data, err := promptFiles.ReadFile("prompts/" + name + ".txt")
	return string(data), err
}
