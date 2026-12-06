package provider

import (
	"fmt"
	"time"

	"github.com/pruuk/council_of_skeptics/internal/secerr"
)

// ProviderConfig holds provider-layer configuration decoupled from internal/config.
type ProviderConfig struct {
	Provider     string
	Model        string
	Timeout      time.Duration
	ClaudeBinary string
	ClaudeEffort string
	OllamaHost   string
	Mock         *MockConfig
}

// New constructs a Provider for cfg.Provider ("claude", "ollama", or "mock").
// Returns secerr.ErrValidation for unknown provider names or invalid settings.
func New(cfg ProviderConfig) (Provider, error) {
	switch cfg.Provider {
	case "claude":
		return NewClaudeProvider(ClaudeConfig{
			Binary:         cfg.ClaudeBinary,
			Model:          cfg.Model,
			Effort:         cfg.ClaudeEffort,
			DefaultTimeout: cfg.Timeout,
		})
	case "ollama":
		return NewOllamaProvider(OllamaConfig{
			Host:           cfg.OllamaHost,
			Model:          cfg.Model,
			DefaultTimeout: cfg.Timeout,
		})
	case "mock":
		mc := MockConfig{
			Model:          cfg.Model,
			DefaultTimeout: cfg.Timeout,
		}
		if cfg.Mock != nil {
			mc = *cfg.Mock
			if mc.Model == "" {
				mc.Model = cfg.Model
			}
			if mc.DefaultTimeout == 0 {
				mc.DefaultTimeout = cfg.Timeout
			}
		}
		return NewMockProvider(mc), nil
	default:
		return nil, fmt.Errorf("%w: unknown provider %q (must be one of: claude, ollama, mock)", secerr.ErrValidation, cfg.Provider)
	}
}
