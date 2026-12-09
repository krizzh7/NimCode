package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/portability"
	"github.com/nimcode/nimcode/internal/providers"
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
	a.modelsMu.Lock()
	if entry, ok := a.modelsCache[a.Cfg.Provider]; ok {
		for _, m := range entry.models {
			add(m)
		}
	}
	a.modelsMu.Unlock()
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
	if !a.modelAvailable(name) && !force {
		// Consult the provider's live model list once (TTL-cached); offline
		// failures fall back to the configured list.
		if _, _, derr := a.DiscoverModels(ctx); derr != nil || !a.modelAvailable(name) {
			msg := fmt.Sprintf("No model named %q. Available: %s", name, strings.Join(a.AvailableModels(), ", "))
			if sugg := closestModel(name, a.AvailableModels()); sugg != "" {
				msg += fmt.Sprintf("\nDid you mean %q? Use /model %s", sugg, sugg)
			}
			return portability.Package{}, "", fmt.Errorf("%s", msg)
		}
	}
	if force && !a.modelAvailable(name) {
		warn = fmt.Sprintf("warning: %q is not in the known model list; it is unverified", name)
	}
	pkg, err := a.SwitchModelWithContext(ctx, name)
	return pkg, warn, err
}

// modelsEntry caches a provider's discovered model list.
type modelsEntry struct {
	models []string
	at     time.Time
}

const modelsTTL = 5 * time.Minute

// DiscoverModels queries the provider's /models endpoint, caching results for
// a short TTL. It reports whether the cached value was used.
func (a *App) DiscoverModels(ctx context.Context) (models []string, cached bool, err error) {
	a.modelsMu.Lock()
	if entry, ok := a.modelsCache[a.Cfg.Provider]; ok && time.Since(entry.at) < modelsTTL {
		cp := append([]string(nil), entry.models...)
		a.modelsMu.Unlock()
		return cp, true, nil
	}
	a.modelsMu.Unlock()

	key := ""
	if src := a.keySource(); src != nil {
		if k, kerr := src(); kerr == nil {
			key = k
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(a.Cfg.BaseURL, "/")+"/models", nil)
	if err != nil {
		return nil, false, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("models endpoint returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, false, err
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, fmt.Errorf("models response: %w", err)
	}
	seen := map[string]bool{}
	var out []string
	add := func(x string) {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	for _, d := range payload.Data {
		add(d.ID)
	}
	for _, m := range payload.Models {
		if m.ID != "" {
			add(m.ID)
		} else {
			add(m.Name)
		}
	}
	sort.Strings(out)
	a.modelsMu.Lock()
	if a.modelsCache == nil {
		a.modelsCache = map[string]modelsEntry{}
	}
	a.modelsCache[a.Cfg.Provider] = modelsEntry{models: out, at: time.Now()}
	a.modelsMu.Unlock()
	return out, false, nil
}

// ModelContextWindow resolves a model's context capacity. It never guesses:
// an explicit per-model map wins, then registry metadata, then the global
// override, otherwise zero (unknown).
func (a *App) ModelContextWindow(model string) int {
	if n, ok := a.Cfg.ModelContextWindows[model]; ok && n > 0 {
		return n
	}
	if a.Providers != nil {
		for _, mo := range a.Providers.Models(a.Cfg.Provider) {
			if mo.ID == model && mo.ContextWindow > 0 {
				return mo.ContextWindow
			}
		}
	}
	if a.Cfg.ModelContextWindow > 0 {
		return a.Cfg.ModelContextWindow
	}
	return 0
}

// SaveModelCredential registers a model and its vault-backed key under a
// provider. The key itself is stored by the caller in the credential store.
func (a *App) SaveModelCredential(ctx context.Context, providerID, baseURL, model, credentialRef string) error {
	if a.Providers != nil {
		if _, ok := a.Providers.Get(providerID); !ok {
			if err := a.Providers.Register(providers.Provider{ID: providerID, Name: providerID, Type: "openai-compatible", Endpoint: baseURL}); err != nil {
				return err
			}
		}
		if err := a.Providers.AddModel(providerID, providers.Model{ID: model, Enabled: true}); err != nil && !strings.Contains(err.Error(), "already exists") {
			return err
		}
		keyID := "vault-" + credentialSlug(model)
		if err := a.Providers.AddKey(providerID, providers.KeyProfile{ID: keyID, CredentialRef: credentialRef, Priority: 10}); err != nil && !strings.Contains(err.Error(), "already exists") {
			return err
		}
	}
	for _, x := range a.Cfg.Models {
		if x == model {
			return nil
		}
	}
	a.Cfg.Models = append(a.Cfg.Models, model)
	return nil
}

// credentialSlug makes a credential-reference-safe name.
func credentialSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
