// Package providers is the runtime registry of providers, model metadata, and
// API-key profiles.
//
// It never stores secrets: a KeyProfile references an entry in the credential
// vault. Capabilities and pricing that are not declared remain unknown rather
// than being assumed.
package providers

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Capability is a model feature.
type Capability string

const (
	CapText       Capability = "text"
	CapStreaming  Capability = "streaming"
	CapTools      Capability = "tools"
	CapStructured Capability = "structured"
	CapVision     Capability = "vision"
	CapReasoning  Capability = "reasoning"
)

// Model is a model entry. An absent capability means unknown.
type Model struct {
	ID            string
	ProviderID    string
	Name          string
	ContextWindow int
	Capabilities  map[Capability]bool
	PricingRef    string // provider-owned pricing metadata; no cost is invented
	Enabled       bool
}

// Supports reports a capability. Unknown is false.
func (m Model) Supports(c Capability) bool { return m.Capabilities[c] }

// KeyHealth is the state of one API key.
type KeyHealth string

const (
	KeyUnknown        KeyHealth = "unknown"
	KeyHealthy        KeyHealth = "healthy"
	KeyRateLimited    KeyHealth = "rate-limited"
	KeyQuotaExhausted KeyHealth = "quota-exhausted"
	KeyInvalid        KeyHealth = "invalid"
	KeyDisabled       KeyHealth = "disabled"
)

// KeyProfile is one API key identity. CredentialRef names a vault entry.
type KeyProfile struct {
	ID               string
	ProviderID       string
	Name             string
	CredentialRef    string
	Enabled          bool
	Priority         int
	Health           KeyHealth
	Requests         int
	Failures         int
	InputTokens      int
	OutputTokens     int
	LastUsed         time.Time
	RateLimitedUntil time.Time
}

// ProviderHealth summarizes a provider.
type ProviderHealth string

const (
	HealthUnknown     ProviderHealth = "unknown"
	HealthAvailable   ProviderHealth = "available"
	HealthDegraded    ProviderHealth = "degraded"
	HealthUnavailable ProviderHealth = "unavailable"
)

// Provider is one configured backend.
type Provider struct {
	ID       string
	Name     string
	Type     string
	Endpoint string
	Timeout  time.Duration
	Models   []Model
	Keys     []KeyProfile
}

// Registry is safe for concurrent use.
type Registry struct {
	mu        sync.Mutex
	providers map[string]*Provider
	order     []string
	rr        map[string]int
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{providers: map[string]*Provider{}, rr: map[string]int{}}
}

func (r *Registry) Register(p Provider) error {
	p.ID = strings.TrimSpace(p.ID)
	if p.ID == "" {
		return errors.New("provider id is empty")
	}
	if strings.ContainsAny(p.ID, " \t/\\") {
		return fmt.Errorf("invalid provider id %q", p.ID)
	}
	if p.Name == "" {
		p.Name = p.ID
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.providers[p.ID]; ok {
		return fmt.Errorf("provider %q already registered", p.ID)
	}
	cp := p
	cp.Models = append([]Model(nil), p.Models...)
	cp.Keys = append([]KeyProfile(nil), p.Keys...)
	r.providers[p.ID] = &cp
	r.order = append(r.order, p.ID)
	return nil
}

// Get returns a copy of a provider.
func (r *Registry) Get(id string) (Provider, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[id]
	if !ok {
		return Provider{}, false
	}
	return copyProvider(p), true
}

// List returns providers sorted by ID.
func (r *Registry) List() []Provider {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Provider, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, copyProvider(r.providers[id]))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Remove deletes a provider.
func (r *Registry) Remove(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.providers[id]; !ok {
		return fmt.Errorf("provider %q not found", id)
	}
	delete(r.providers, id)
	for i, x := range r.order {
		if x == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	return nil
}

func copyProvider(p *Provider) Provider {
	cp := *p
	cp.Models = append([]Model(nil), p.Models...)
	for i := range cp.Models {
		if p.Models[i].Capabilities != nil {
			cp.Models[i].Capabilities = map[Capability]bool{}
			for k, v := range p.Models[i].Capabilities {
				cp.Models[i].Capabilities[k] = v
			}
		}
	}
	cp.Keys = append([]KeyProfile(nil), p.Keys...)
	return cp
}

// AddKey registers a key profile. Priority defaults to 100 and health to
// unknown.
func (r *Registry) AddKey(providerID string, k KeyProfile) error {
	k.ID = strings.TrimSpace(k.ID)
	if k.ID == "" {
		return errors.New("key id is empty")
	}
	if strings.TrimSpace(k.CredentialRef) == "" {
		return errors.New("credential reference is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[providerID]
	if !ok {
		return fmt.Errorf("provider %q not found", providerID)
	}
	for _, x := range p.Keys {
		if x.ID == k.ID {
			return fmt.Errorf("key %q already exists for %q", k.ID, providerID)
		}
	}
	k.ProviderID = providerID
	if k.Name == "" {
		k.Name = k.ID
	}
	if k.Priority == 0 {
		k.Priority = 100
	}
	if k.Health == "" {
		k.Health = KeyUnknown
	}
	if !k.Enabled && k.Health != KeyDisabled {
		// New keys are enabled unless explicitly disabled.
		k.Enabled = true
	}
	p.Keys = append(p.Keys, k)
	return nil
}

// SetKeyEnabled enables or disables a key.
func (r *Registry) SetKeyEnabled(providerID, keyID string, enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, err := r.keyLocked(providerID, keyID)
	if err != nil {
		return err
	}
	k.Enabled = enabled
	if !enabled {
		k.Health = KeyDisabled
	} else if k.Health == KeyDisabled {
		k.Health = KeyUnknown
	}
	return nil
}

// RemoveKey deletes a key profile.
func (r *Registry) RemoveKey(providerID, keyID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[providerID]
	if !ok {
		return fmt.Errorf("provider %q not found", providerID)
	}
	for i, x := range p.Keys {
		if x.ID == keyID {
			p.Keys = append(p.Keys[:i], p.Keys[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("key %q not found", keyID)
}

func (r *Registry) keyLocked(providerID, keyID string) (*KeyProfile, error) {
	p, ok := r.providers[providerID]
	if !ok {
		return nil, fmt.Errorf("provider %q not found", providerID)
	}
	for i := range p.Keys {
		if p.Keys[i].ID == keyID {
			return &p.Keys[i], nil
		}
	}
	return nil, fmt.Errorf("key %q not found", keyID)
}

// Keys returns copies of a provider's key profiles.
func (r *Registry) Keys(providerID string) []KeyProfile {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[providerID]
	if !ok {
		return nil
	}
	return append([]KeyProfile(nil), p.Keys...)
}

// AddModel registers model metadata.
func (r *Registry) AddModel(providerID string, m Model) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[providerID]
	if !ok {
		return fmt.Errorf("provider %q not found", providerID)
	}
	if strings.TrimSpace(m.ID) == "" {
		return errors.New("model id is empty")
	}
	for _, x := range p.Models {
		if x.ID == m.ID {
			return fmt.Errorf("model %q already exists", m.ID)
		}
	}
	m.ProviderID = providerID
	if m.Name == "" {
		m.Name = m.ID
	}
	p.Models = append(p.Models, m)
	return nil
}

// Models lists a provider's models.
func (r *Registry) Models(providerID string) []Model {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[providerID]
	if !ok {
		return nil
	}
	out := append([]Model(nil), p.Models...)
	for i := range out {
		if p.Models[i].Capabilities != nil {
			out[i].Capabilities = map[Capability]bool{}
			for k, v := range p.Models[i].Capabilities {
				out[i].Capabilities[k] = v
			}
		}
	}
	return out
}

// Strategy chooses among eligible keys.
type Strategy string

const (
	StrategyPriority     Strategy = "priority"
	StrategyRoundRobin   Strategy = "round-robin"
	StrategyHealth       Strategy = "health"
	StrategyRateLimit    Strategy = "rate-limit"
	StrategyUserSelected Strategy = "user-selected"
)

// SelectKey returns an eligible key. It never returns a disabled, invalid,
// quota-exhausted, or currently rate-limited key.
func (r *Registry) SelectKey(providerID string, strategy Strategy, preferred string, now time.Time) (*KeyProfile, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[providerID]
	if !ok {
		return nil, fmt.Errorf("provider %q not found", providerID)
	}
	if now.IsZero() {
		now = time.Now()
	}
	var eligible []KeyProfile
	for _, k := range p.Keys {
		if !k.Enabled || k.Health == KeyInvalid || k.Health == KeyQuotaExhausted || k.Health == KeyDisabled {
			continue
		}
		if !k.RateLimitedUntil.IsZero() && now.Before(k.RateLimitedUntil) {
			continue
		}
		eligible = append(eligible, k)
	}
	if len(eligible) == 0 {
		return nil, fmt.Errorf("no available API key for provider %q", providerID)
	}
	if strategy == StrategyUserSelected {
		if preferred == "" {
			return nil, errors.New("user-selected strategy requires a preferred key")
		}
		for i := range eligible {
			if eligible[i].ID == preferred {
				out := eligible[i]
				return &out, nil
			}
		}
		return nil, fmt.Errorf("preferred key %q is not eligible", preferred)
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		a, b := eligible[i], eligible[j]
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if !a.LastUsed.Equal(b.LastUsed) {
			return a.LastUsed.Before(b.LastUsed)
		}
		return a.ID < b.ID
	})
	var chosen KeyProfile
	switch strategy {
	case StrategyRoundRobin:
		i := r.rr[providerID] % len(eligible)
		r.rr[providerID] = (i + 1) % len(eligible)
		chosen = eligible[i]
	case StrategyHealth:
		rank := func(k KeyProfile) int {
			switch k.Health {
			case KeyHealthy:
				return 0
			case KeyUnknown:
				return 1
			default:
				return 2
			}
		}
		sort.SliceStable(eligible, func(i, j int) bool { return rank(eligible[i]) < rank(eligible[j]) })
		chosen = eligible[0]
	case StrategyRateLimit:
		sort.SliceStable(eligible, func(i, j int) bool {
			a, b := eligible[i], eligible[j]
			if a.Requests != b.Requests {
				return a.Requests < b.Requests
			}
			return a.Priority < b.Priority
		})
		chosen = eligible[0]
	default: // priority
		chosen = eligible[0]
	}
	out := chosen
	return &out, nil
}

// Outcome reports one request's result for a key.
type Outcome struct {
	Err          error
	HTTPStatus   int
	InputTokens  int
	OutputTokens int
	RetryAfter   time.Duration
	Now          time.Time
}

// RecordResult updates health and usage. Authentication failures invalidate the
// key; rate limits set a cooldown; quota errors exhaust it; server or network
// errors do not invalidate a key.
func (r *Registry) RecordResult(providerID, keyID string, o Outcome) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, err := r.keyLocked(providerID, keyID)
	if err != nil {
		return err
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	k.Requests++
	k.InputTokens += o.InputTokens
	k.OutputTokens += o.OutputTokens
	k.LastUsed = now
	switch {
	case o.Err == nil && (o.HTTPStatus == 0 || o.HTTPStatus < 400):
		k.Health = KeyHealthy
	case o.HTTPStatus == 401 || o.HTTPStatus == 403:
		k.Health = KeyInvalid
		k.Failures++
	case o.HTTPStatus == 429:
		k.Health = KeyRateLimited
		k.Failures++
		wait := o.RetryAfter
		if wait <= 0 {
			wait = time.Minute
		}
		k.RateLimitedUntil = now.Add(wait)
	case o.HTTPStatus == 402:
		k.Health = KeyQuotaExhausted
		k.Failures++
	default:
		k.Failures++
	}
	return nil
}

// Health reports a provider's derived health from its keys.
func (r *Registry) Health(providerID string) ProviderHealth {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[providerID]
	if !ok {
		return HealthUnknown
	}
	if len(p.Keys) == 0 {
		return HealthUnknown
	}
	available, total := 0, 0
	for _, k := range p.Keys {
		if !k.Enabled {
			continue
		}
		total++
		if k.Health != KeyInvalid && k.Health != KeyQuotaExhausted {
			available++
		}
	}
	switch {
	case total == 0:
		return HealthUnavailable
	case available == 0:
		return HealthUnavailable
	case available < total:
		return HealthDegraded
	}
	return HealthAvailable
}

// KeyChecker tests a key's connectivity. It receives the profile (including
// the credential reference) and must resolve the secret itself; no secret is
// held by the registry.
type KeyChecker func(ctx context.Context, k KeyProfile) error

// TestKey runs a connectivity check and records the outcome. A successful
// check marks the key healthy; a failed one records a failure and leaves the
// health unknown (the checker must use RecordResult for 401/429 details).
func (r *Registry) TestKey(ctx context.Context, providerID, keyID string, check KeyChecker) error {
	if check == nil {
		return errors.New("no key checker")
	}
	r.mu.Lock()
	k, err := r.keyLocked(providerID, keyID)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	profile := *k
	r.mu.Unlock()

	checkErr := check(ctx, profile)

	r.mu.Lock()
	defer r.mu.Unlock()
	current, err := r.keyLocked(providerID, keyID)
	if err != nil {
		return err
	}
	if checkErr != nil {
		current.Failures++
		return checkErr
	}
	current.Health = KeyHealthy
	return nil
}
