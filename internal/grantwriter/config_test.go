package grantwriter

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/secretaccess"
)

func validConfig() Config {
	return Config{
		Store: StoreConfig{Address: "https://openbao.example.com:8200", JWTFile: "/var/run/token"},
		Layout: secretaccess.Layout{ReaderMount: "jwt-local", ReaderAudience: "https://bao.example.com/c/local",
			ClusterAudienceBase: "https://bao.example.com"},
		Callers: []Caller{{Name: "controller", Subject: "system:serviceaccount:platform:controller",
			Readers: []secretaccess.Reader{{Purpose: "deployer", Subject: "system:serviceaccount:platform:controller", TokenTTL: "15m"}},
			Destroy: &Actor{}}},
	}
}

func TestNew_DefaultsReserveTheReaderCluster(t *testing.T) {
	s, err := New(validConfig(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.cfg.ReservedClusters; len(got) != 1 || got[0] != "local" {
		t.Errorf("reserved clusters = %v, want the store's own", got)
	}
	d := s.cfg.Callers[0].Destroy
	if d.Subject != "system:serviceaccount:platform:controller" || d.Expires != "10m" {
		t.Errorf("destroy defaults = %+v", d)
	}
}

func TestNew_Refuses(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"plaintext store":       func(c *Config) { c.Store.Address = "http://openbao.example.com:8200" },
		"no jwt file":           func(c *Config) { c.Store.JWTFile = "" },
		"not a jwt mount":       func(c *Config) { c.Layout.ReaderMount = "kubernetes" },
		"one audience for both": func(c *Config) { c.CallerAudience = c.Layout.ReaderAudience },
		"unknown env id rule":   func(c *Config) { c.EnvIDs = "guid" },
		"two callers one name":  func(c *Config) { c.Callers = append(c.Callers, c.Callers[0]) },
		"short check interval":  func(c *Config) { c.CheckInterval = "1s" },
		"a purpose declared twice": func(c *Config) {
			c.Callers = append(c.Callers, Caller{Name: "other", Subject: "system:serviceaccount:platform:other",
				Readers: c.Callers[0].Readers})
		},
	} {
		c := validConfig()
		mutate(&c)
		if _, err := New(c, slog.New(slog.DiscardHandler)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoadConfig_RefusesAnUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"reserved_cluster":["a"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "reserved_cluster") {
		t.Errorf("err = %v", err)
	}
}

func TestCheckShape(t *testing.T) {
	const env = "22222222-2222-4222-8222-222222222222"
	s, err := New(validConfig(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	dir := "secret/data/tenants/org/" + env
	read := func(path string) string { return "path \"" + path + "\" {\n  capabilities = [\"read\"]\n}\n" }
	if err := s.checkShape(read(dir+"/A") + read(dir+"/B")); err != nil {
		t.Errorf("exact reads: %v", err)
	}
	for name, text := range map[string]string{
		"empty":            "",
		"a glob":           read(dir + "/*"),
		"two envs":         read(dir+"/A") + read("secret/data/tenants/org2/"+env+"/A"),
		"outside tenants":  read("secret/data/platform/x/y/A"),
		"the whole store":  read("*"),
		"appended block":   read(dir+"/A") + "path \"sys/*\" { capabilities = [\"sudo\"] }",
		"other parameters": "path \"" + dir + "/A\" {\n  capabilities = [\"read\"]\n  allowed_parameters = {}\n}\n",
		"a write":          "path \"" + dir + "/A\" {\n  capabilities = [\"update\"]\n}\n",
	} {
		if s.checkShape(text) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
