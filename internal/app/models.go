package app

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/nimcode/nimcode/internal/portability"
)

// AvailableModels lists the current model, configured models, and models
// registered for the active provider.
func (a *App) AvailableModels() []string {
	seen := map[string]bool{}
	var out []string
	add := func(x string) {
		x = strings.TrimSpace(x)
		if x == "" || seen[x] {
			return
		}
		seen[x] = true
		out = append(out, x)
	}
	add(a.Cfg.Model)
	for _, x := range a.Cfg.Models {
		add(x)
	}
	if a.Providers != nil {
		for _, mo := range a.Providers.Models(a.Cfg.Provider) {
			add(mo.ID)
		}
	}
	sort.Strings(out)
	return out
}

func (a *App) modelAvailable(name string) bool {
	for _, x := range a.AvailableModels() {
		if x == name {
			return true
		}
	}
	return false
}

// closestModel returns the nearest known name within a small edit distance.
func closestModel(name string, list []string) string {
	best, bestDist := "", 4
	for _, x := range list {
		if d := editDistance(strings.ToLower(name), strings.ToLower(x)); d < bestDist {
			best, bestDist = x, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur := make([]int, len(br)+1)
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(br)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// SwitchModelValidated rejects unknown models unless force is set, then switches.
// It returns a warning for forced unlisted models.
func (a *App) SwitchModelValidated(ctx context.Context, name string, force bool) (portability.Package, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return portability.Package{}, "", fmt.Errorf("model name is empty")
	}
	warn := ""
	if !a.modelAvailable(name) {
		if !force {
			msg := fmt.Sprintf("No model named %q. Available: %s", name, strings.Join(a.AvailableModels(), ", "))
			if sugg := closestModel(name, a.AvailableModels()); sugg != "" {
				msg += fmt.Sprintf("\nDid you mean %q? Use /model %s", sugg, sugg)
			}
			return portability.Package{}, "", fmt.Errorf("%s", msg)
		}
		warn = fmt.Sprintf("warning: %q is not in the known model list; it is unverified", name)
	}
	pkg, err := a.SwitchModelWithContext(ctx, name)
	return pkg, warn, err
}
