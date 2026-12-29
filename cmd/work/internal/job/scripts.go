package job

import (
	"embed"
	"fmt"
)

// scripts holds lib.sh, which work exec supplies to every job, and
// template.sh, which work agents prints. Edit them, not Go strings.
//
//go:embed scripts/*.sh
var scripts embed.FS

// Template returns template.sh, the job template agents start from.
func Template() ([]byte, error) {
	data, err := scripts.ReadFile("scripts/template.sh")
	if err != nil {
		return nil, fmt.Errorf("read embedded template.sh: %w", err)
	}
	return data, nil
}
