package config

// Loader is hand-written beside forge's generated config_gen.go: the package
// is forge's generated config package, so it needs no contract.go.
type Loader struct{}

func (l *Loader) Load() (*Config, error) { return &Config{}, nil }
