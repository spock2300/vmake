package kconfig

import (
	"fmt"
	"os"

	"github.com/spock2300/vmake/pkg/api"
)

func ApplyPatches(configPath string, patches map[string]string) error {
	if len(patches) == 0 {
		return nil
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", configPath, err)
	}
	if err := os.WriteFile(configPath, []byte(api.BindPatchedKConfig(string(data), patches)), 0644); err != nil {
		return fmt.Errorf("write %s: %w", configPath, err)
	}
	return nil
}
