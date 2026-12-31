package projectconfig

import (
	"embed"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed recommended-mcps.yaml
var recommendedMCPsFS embed.FS

// RecommendedMCPConfig represents the structure of recommended-mcps.yaml
type RecommendedMCPConfig struct {
	Recommended []RecommendedMCP `yaml:"recommended"`
}

// ConfigField represents a configuration field that needs user input
type ConfigField struct {
	Key               string `yaml:"key"`
	Label             string `yaml:"label"`
	Type              string `yaml:"type"` // text, password, url
	Required          bool   `yaml:"required"`
	Placeholder       string `yaml:"placeholder,omitempty"`
	HelpText          string `yaml:"helpText,omitempty"`
	ValidationRegex   string `yaml:"validationRegex,omitempty"`
	ValidationMessage string `yaml:"validationMessage,omitempty"`
}

// RecommendedMCP represents a single recommended MCP server
type RecommendedMCP struct {
	Name              string             `yaml:"name"`
	DisplayName       string             `yaml:"displayName"`
	Description       string             `yaml:"description"`
	Category          string             `yaml:"category"`
	SetupRequired     bool               `yaml:"setupRequired,omitempty"`
	SetupInstructions string             `yaml:"setupInstructions,omitempty"`
	ConfigTemplate    string             `yaml:"configTemplate,omitempty"`
	ConfigFields      []ConfigField      `yaml:"configFields,omitempty"`
	DocsURL           string             `yaml:"docsUrl,omitempty"`
	Bundles           *RecommendedBundle `yaml:"bundles,omitempty"`
	Config            MCPServerConfig    `yaml:"config"`
}

type RecommendedBundle struct {
	Skills []RecommendedSkillBundle `yaml:"skills,omitempty"`
}

type RecommendedSkillBundle struct {
	Name           string                 `yaml:"name"`
	Description    string                 `yaml:"description,omitempty"`
	TargetScope    string                 `yaml:"targetScope,omitempty"`
	ConflictPolicy string                 `yaml:"conflictPolicy,omitempty"`
	Files          []RecommendedSkillFile `yaml:"files"`
}

type RecommendedSkillFile struct {
	Path    string `yaml:"path"`
	Content string `yaml:"content"`
}

// MCPServerConfig is the YAML representation (uses map for env)
type MCPServerConfig struct {
	Command string            `yaml:"command"`
	Args    []string          `yaml:"args,omitempty"`
	Env     map[string]string `yaml:"env,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Type    string            `yaml:"type"`
	URL     string            `yaml:"url,omitempty"`
	// DirScoped is MCPServer.DirScoped. The catalog's proto has no field for
	// it, so InstallServer copies it from here onto a config that matches
	// the entry (Matches).
	DirScoped bool `yaml:"dirScoped,omitempty"`
}

// ToMCPServer converts MCPServerConfig to the internal MCPServer format
func (c MCPServerConfig) ToMCPServer() MCPServer {
	server := MCPServer{
		Command:   c.Command,
		Args:      c.Args,
		Headers:   c.Headers,
		Type:      MCPType(c.Type),
		URL:       c.URL,
		DirScoped: c.DirScoped,
	}

	// Convert env from map to []string
	if len(c.Env) > 0 {
		server.Env = make([]string, 0, len(c.Env))
		for k, v := range c.Env {
			server.Env = append(server.Env, k+"="+v)
		}
	}

	return server
}

// Matches reports whether server runs what this entry recommends: the same
// transport and command and args for stdio, the same URL and the entry's
// headers for http and sse, each as written in the catalog with its ${VAR}
// references unexpanded. Env values are not compared: they hold what the user
// entered.
//
// The entry's headers count because they name the env keys a hosted server's
// credential is read from: one that sends another key, or a literal token,
// ignores the entry's settings. Headers the entry does not send are allowed.
//
// A server that shares an entry's name but runs something else is the
// user's own, as is one installed from an older version of the entry, so
// what the entry requires does not apply to it.
func (r RecommendedMCP) Matches(server MCPServer) bool {
	want := r.Config.ToMCPServer()
	if want.Type == "" {
		want.Type = MCPStdio
	}
	if server.Type == "" {
		server.Type = MCPStdio
	}
	if server.Type != want.Type {
		return false
	}
	if want.Type == MCPStdio {
		return server.Command == want.Command && slices.Equal(server.Args, want.Args)
	}
	return server.URL == want.URL && sendsHeaders(server.Headers, want.Headers)
}

// sendsHeaders reports whether got sends every header in want with the same
// value. Header names are case-insensitive, so every spelling of one must agree.
func sendsHeaders(got, want map[string]string) bool {
	for name, value := range want {
		found := false
		for k, v := range got {
			if !strings.EqualFold(k, name) {
				continue
			}
			if v != value {
				return false
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return true
}

// LoadRecommendedMCPs loads the recommended MCPs from the embedded YAML file
func LoadRecommendedMCPs() (*RecommendedMCPConfig, error) {
	data, err := recommendedMCPsFS.ReadFile("recommended-mcps.yaml")
	if err != nil {
		return nil, fmt.Errorf("failed to read recommended-mcps.yaml: %w", err)
	}

	var config RecommendedMCPConfig
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse recommended-mcps.yaml: %w", err)
	}

	return &config, nil
}
