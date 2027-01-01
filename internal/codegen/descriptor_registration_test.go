package codegen

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestDescriptorBuilderRegistrationLastWins(t *testing.T) {
	descriptorBuilderMu.RLock()
	oldBuilder, oldPolicyBuilder := descriptorBuilder, descriptorContextBuilder
	descriptorBuilderMu.RUnlock()
	t.Cleanup(func() {
		descriptorBuilderMu.Lock()
		defer descriptorBuilderMu.Unlock()
		descriptorBuilder, descriptorContextBuilder = oldBuilder, oldPolicyBuilder
	})

	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, "proto"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "proto", "test.proto"), []byte("syntax = \"proto3\";\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	legacyErr := errors.New("legacy builder called")
	policyErr := errors.New("policy builder called")
	legacy := func(dir string) error {
		if dir != projectDir {
			t.Errorf("builder directory = %q, want %q", dir, projectDir)
		}
		return legacyErr
	}
	policy := func(dir string, quiet bool) error {
		if dir != projectDir || !quiet {
			t.Errorf("policy builder arguments = (%q, %v), want (%q, true)", dir, quiet, projectDir)
		}
		return policyErr
	}

	t.Run("legacy then policy", func(t *testing.T) {
		RegisterDescriptorBuilder(legacy)
		RegisterDescriptorPolicyBuilder(policy)
		descriptorBuilderMu.RLock()
		legacyRegistered := descriptorBuilder != nil
		descriptorBuilderMu.RUnlock()
		if legacyRegistered {
			t.Fatal("policy registration retained the legacy builder")
		}
		if _, err := LoadDescriptorWithQuiet(projectDir, true); !errors.Is(err, policyErr) {
			t.Fatalf("load error = %v, want policy builder error", err)
		}
	})

	t.Run("policy then legacy", func(t *testing.T) {
		RegisterDescriptorPolicyBuilder(policy)
		RegisterDescriptorBuilder(legacy)
		descriptorBuilderMu.RLock()
		policyRegistered := descriptorContextBuilder != nil
		descriptorBuilderMu.RUnlock()
		if policyRegistered {
			t.Fatal("legacy registration retained the policy builder")
		}
		if _, err := LoadDescriptorWithQuiet(projectDir, true); !errors.Is(err, legacyErr) {
			t.Fatalf("load error = %v, want legacy builder error", err)
		}
	})
}

// TestDescriptorBuilderRegistrationIsSafeForConcurrentUse pins the fix for the
// data race between cli.NewRootCmd's registration and descriptor loads in
// other goroutines (control-plane#3975): under -race this fails without
// descriptorBuilderMu.
func TestDescriptorBuilderRegistrationIsSafeForConcurrentUse(t *testing.T) {
	descriptorBuilderMu.RLock()
	oldBuilder, oldPolicyBuilder := descriptorBuilder, descriptorContextBuilder
	descriptorBuilderMu.RUnlock()
	t.Cleanup(func() {
		descriptorBuilderMu.Lock()
		defer descriptorBuilderMu.Unlock()
		descriptorBuilder, descriptorContextBuilder = oldBuilder, oldPolicyBuilder
	})

	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, "proto"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "proto", "test.proto"), []byte("syntax = \"proto3\";\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	builderErr := errors.New("builder called")
	legacy := func(string) error { return builderErr }
	policy := func(string, bool) error { return builderErr }

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if j%2 == 0 {
					RegisterDescriptorPolicyBuilder(policy)
				} else {
					RegisterDescriptorBuilder(legacy)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if DescriptorBuilderRegistered() {
					if _, err := LoadDescriptorWithQuiet(projectDir, true); !errors.Is(err, builderErr) {
						t.Errorf("load error = %v, want the registered builder's error", err)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
}
