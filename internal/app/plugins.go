package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/plugins"
)

// PluginDir is the workspace plugin directory.
func (a *App) PluginDir() string { return filepath.Join(a.WS.Root, ".nimcode", "plugins") }

// AddPlugin validates an executable, copies it into the plugin directory, and
// reloads the plugin tools.
func (a *App) AddPlugin(src string) (string, error) {
	info, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", src)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("%s is not executable", src)
	}
	if info.Size() > 1<<20 {
		return "", fmt.Errorf("%s is too large (max 1MB)", src)
	}
	dir := a.PluginDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, filepath.Base(src))
	if _, err := os.Stat(dst); err == nil {
		return "", fmt.Errorf("%s already exists; remove it first", dst)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		return "", err
	}
	if err := a.ReloadPlugins(); err != nil {
		return dst, err
	}
	return dst, nil
}

// RemovePlugin deletes a plugin by name and reloads.
func (a *App) RemovePlugin(name string) error {
	set, _ := plugins.Load(a.PluginDir())
	pl, ok := pluginByName(set, name)
	if !ok {
		return fmt.Errorf("plugin %q not found", name)
	}
	if err := os.Remove(pl.Path); err != nil {
		return err
	}
	return a.ReloadPlugins()
}

// ReloadPlugins rebuilds plugin tools, replacing only previously loaded ones.
func (a *App) ReloadPlugins() error {
	set, errs := plugins.Load(a.PluginDir())
	a.Plugins = set
	kept := a.Exec.Extra[:0]
	for _, x := range a.Exec.Extra {
		if !strings.HasPrefix(x.Owner, "plugin:") {
			kept = append(kept, x)
		}
	}
	a.Exec.Extra = kept
	if a.Cfg.Plugins.Enabled {
		a.Exec.Extra = append(a.Exec.Extra, set.Tools([]string{a.Cfg.APIKeyEnv}, 30*time.Second, a.WS.Root)...)
	}
	if len(errs) > 0 {
		return errs[0]
	}
	return nil
}

func pluginByName(set *plugins.Set, name string) (plugins.Plugin, bool) {
	for _, p := range set.List() {
		if p.Name == name {
			return p, true
		}
	}
	return plugins.Plugin{}, false
}
