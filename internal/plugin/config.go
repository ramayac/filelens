package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ramayac/filelens/internal/term"
)

const maxConfigFileBytes = 1024 * 1024 // 1 MiB safety bound for config.json

type fileSchema struct {
	Plugins map[string]PluginConfig `json:"plugins,omitempty"`
}

// ResolveConfigPath returns the XDG config.json path (~/.config/filelens/config.json),
// honoring FILELENS_CONFIG ("none" or "/dev/null" disables disk config) and XDG_CONFIG_HOME.
func ResolveConfigPath(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if explicit := strings.TrimSpace(getenv("FILELENS_CONFIG")); explicit != "" {
		if strings.EqualFold(explicit, "none") || filepath.Clean(explicit) == "/dev/null" {
			return ""
		}
		return filepath.Clean(explicit)
	}
	if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "filelens", "config.json")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "filelens", "config.json")
	}
	return ""
}

// LoadFileConfigs reads and validates plugins.<id> blocks from path.
// Missing config.json is not an error and returns (nil, nil).
func LoadFileConfigs(path string, host *Host) (map[string]PluginConfig, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open config %s: %w", path, err)
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	if len(raw) > maxConfigFileBytes {
		return nil, fmt.Errorf("config %s exceeds 1 MiB limit", path)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	return parseFileConfigsBytes(raw, host)
}

func parseFileConfigsBytes(raw []byte, host *Host) (map[string]PluginConfig, error) {
	var parsed fileSchema
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse config JSON: %w", err)
	}
	if host != nil && len(parsed.Plugins) > 0 {
		if err := host.ValidateConfigs(parsed.Plugins); err != nil {
			return nil, err
		}
	}
	return parsed.Plugins, nil
}

// SavePluginEnabled atomically patches plugins.<id>.enabled in path (0600 permissions),
// preserving all unrelated top-level and per-plugin JSON fields (PapyrWM pattern).
func SavePluginEnabled(path string, host *Host, id string, enabled bool) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}\n")
		err = nil
	}
	if err != nil {
		return fmt.Errorf("read config %s: %w", path, err)
	}
	patched, err := patchPluginEnabledJSON(data, id, enabled)
	if err != nil {
		return err
	}
	if _, err := parseFileConfigsBytes(patched, host); err != nil {
		return fmt.Errorf("validate saved config: %w", err)
	}
	if err := writeFileAtomic(path, patched, 0o600); err != nil {
		return fmt.Errorf("save config %s: %w", path, err)
	}
	return nil
}

func patchPluginEnabledJSON(data []byte, id string, enabled bool) ([]byte, error) {
	root := make(map[string]json.RawMessage)
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("config root must be a JSON object: %w", err)
	}
	plugins := make(map[string]json.RawMessage)
	if rawPlugins, ok := root["plugins"]; ok && len(bytes.TrimSpace(rawPlugins)) > 0 && string(bytes.TrimSpace(rawPlugins)) != "null" {
		if err := json.Unmarshal(rawPlugins, &plugins); err != nil {
			return nil, fmt.Errorf("config \"plugins\" must be a JSON object: %w", err)
		}
	}
	entry := make(map[string]json.RawMessage)
	if rawEntry, ok := plugins[id]; ok && len(bytes.TrimSpace(rawEntry)) > 0 && string(bytes.TrimSpace(rawEntry)) != "null" {
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			return nil, fmt.Errorf("config \"plugins.%s\" must be a JSON object: %w", id, err)
		}
	}
	val, err := json.Marshal(enabled)
	if err != nil {
		return nil, err
	}
	entry["enabled"] = val
	plugins[id], err = json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	root["plugins"], err = json.Marshal(plugins)
	if err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	writeErr := tmp.Chmod(perm)
	if writeErr == nil {
		_, writeErr = tmp.Write(data)
	}
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write temporary config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

// ListReport is the JSON output format of `fl --list-plugins --json`.
type ListReport struct {
	ConfigPath string       `json:"config_path,omitempty"`
	Plugins    []PluginInfo `json:"plugins"`
}

// FormatListJSON writes registered plugin snapshots and config path as indented JSON.
func FormatListJSON(w io.Writer, infos []PluginInfo, cfgPath string) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(ListReport{
		ConfigPath: cfgPath,
		Plugins:    infos,
	})
}

// FormatListTable writes a human-readable grouped plugin report for `fl --list-plugins`.
func FormatListTable(w io.Writer, infos []PluginInfo, cfgPath string, noColor bool) error {
	if cfgPath != "" {
		fmt.Fprintf(w, "Config: %s\n\n", term.ShortPath(cfgPath, 72))
	}
	curGroup := ""
	for _, info := range infos {
		if info.Group != curGroup {
			if curGroup != "" {
				fmt.Fprintln(w)
			}
			curGroup = info.Group
			if noColor {
				fmt.Fprintf(w, "── %s ──\n", curGroup)
			} else {
				fmt.Fprintf(w, "\x1b[1;38;5;214m── %s ──\x1b[0m\n", curGroup)
			}
		}
		box := "[ ]"
		if info.Enabled {
			if noColor {
				box = "[x]"
			} else {
				box = "\x1b[1;38;5;78m[x]\x1b[0m"
			}
		}
		status := ""
		if info.Status != "" {
			status = "  [" + info.Status + "]"
		}
		fmt.Fprintf(w, "  %s %-14s %s%s\n", box, info.ID, info.Title, status)
	}
	return nil
}
