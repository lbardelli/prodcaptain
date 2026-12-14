package agentcli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const completionPluginName = "prodcaptain"

func prepareNextCommandPlugin(command CompletionCommand) (string, error) {
	if !command.Valid() {
		return "", fmt.Errorf("invalid completion command")
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate user cache: %w", err)
	}
	digest := sha256.Sum256([]byte(command.ShellCommand()))
	pluginDir := filepath.Join(cacheDir, "prodcaptain", "completion-plugins", "next-"+hex.EncodeToString(digest[:6]))
	if err := writeNextCommandPlugin(pluginDir, command, "1.0.0"); err != nil {
		return "", err
	}
	return pluginDir, nil
}

func writeNextCommandPlugin(pluginDir string, command CompletionCommand, version string) error {
	manifest, err := json.MarshalIndent(map[string]any{
		"name":        completionPluginName,
		"version":     version,
		"description": "ProdCaptain control-channel completion",
		"commands":    "./commands/",
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode completion command plugin: %w", err)
	}
	manifest = append(manifest, '\n')
	next := `---
description: Complete the current ProdCaptain workflow step
---

Run this exact command now, then finish the response:

` + "`" + command.ShellCommand() + "`" + `
`
	files := map[string]string{
		"plugin.json": string(manifest),
		filepath.Join(".claude-plugin", "plugin.json"): string(manifest),
		filepath.Join("commands", "next.md"):           next,
	}
	for relativePath, content := range files {
		path := filepath.Join(pluginDir, relativePath)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return fmt.Errorf("create completion command plugin: %w", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return fmt.Errorf("write completion command plugin: %w", err)
		}
	}
	return nil
}
