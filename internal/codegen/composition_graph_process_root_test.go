package codegen

import "testing"

func TestProcessReadsRootNameDispatchDoesNotBroadcastServerSecrets(t *testing.T) {
	files := parseGoFiles(t, `package cmd
func runRoot(ctx any,deps any,root rootSpec)error{
 if root.Name!="canary" && root.Name!="advisory" {return runServingRoot(ctx,deps,root)}
 use(root.Configs.CanaryConfig.GetListen())
 return nil
}
func runServingRoot(ctx any,deps any,root rootSpec)error{
 cfg,err:=config.Load(nil)
 use(err)
 use(cfg.GetSecretStore())
 return nil
}`)
	inputs := map[string]bool{"CanaryConfig": true}
	probe := runRootConfigReadsOfFor(files, inputs, "canary")
	if got := topLevelReads(probe[rootConfigInput]); len(got) != 0 {
		t.Fatalf("probe read server config: %v", got)
	}
	if got := topLevelReads(probe["CanaryConfig"]); len(got) != 1 || got[0] != "Listen" {
		t.Fatalf("probe lost command config: %v", got)
	}
	server := runRootConfigReadsOfFor(files, inputs, "api")
	if server[rootConfigInput] == nil {
		t.Fatal("server policy secret read disappeared")
	}
}

func TestProcessReadsUnknownBranchRemainsConservative(t *testing.T) {
	files := parseGoFiles(t, `package cmd
func runRoot(ctx any,deps any,root rootSpec)error{
 cfg,err:=config.Load(nil)
 if unknown(){use(cfg.GetSecretStore())}else{use(cfg.GetLog())}
 return err
}`)
	reads := runRootConfigReadsOfFor(files, nil, "api")
	if got := topLevelReads(reads[rootConfigInput]); len(got) != 2 {
		t.Fatalf("unknown branch lost reads: %v", got)
	}
}

func TestProcessReadsDecisiveRootOperandIgnoresUnknownOperand(t *testing.T) {
	files := parseGoFiles(t, `package cmd
func runRoot(ctx any,deps any,root rootSpec)error{
 cfg,err:=config.Load(nil)
 if root.Name=="api" || featureEnabled(cfg.GetFlags()) {use(cfg.GetSecretStore())} else {use(cfg.GetLog())}
 if root.Name!="api" && unknown() {use(cfg.GetDebug())}
 return err
}`)
	got := topLevelReads(runRootConfigReadsOfFor(files, nil, "api")[rootConfigInput])
	want := map[string]bool{"Flags": true, "SecretStore": true}
	if len(got) != len(want) {
		t.Fatalf("api reads = %v, want the condition's operand and the taken branch only", got)
	}
	for _, f := range got {
		if !want[f] {
			t.Fatalf("api reads = %v, want the condition's operand and the taken branch only", got)
		}
	}
}

// What follows a return a root always takes is not that root's: a probe that
// leaves before config.LoadReach reads none of it. Anything the reader cannot
// decide keeps the reads below it.
func TestProcessReadsStopAtAReturnTheRootTakes(t *testing.T) {
	const load = `
 cfg,err:=config.LoadReach(nil,root.Config)
 use(cfg.GetSecretStore())
 return err
}`
	for name, tc := range map[string]struct {
		body  string
		reads map[string]bool // root → reads SecretStore
	}{
		"early return": {
			`if root.Name=="canary" { use(root.Configs.CanaryConfig.GetListen()); return runProbe(ctx,root) }` + load,
			map[string]bool{"canary": false, "api": true},
		},
		"early return in an else": {
			`if root.Name!="canary" { log() } else { return nil }` + load,
			map[string]bool{"canary": false, "api": true},
		},
		"return under a nested root check": {
			`if root.Name=="canary" || root.Name=="advisory" { if root.Name=="canary" { return nil }; log() }` + load,
			map[string]bool{"canary": false, "advisory": true, "api": true},
		},
		"a branch that may not return": {
			`if root.Name=="canary" { if unknown() { return nil } }` + load,
			map[string]bool{"canary": true, "api": true},
		},
		"an undecided branch that returns": {
			`if unknown() { return nil }` + load,
			map[string]bool{"canary": true, "api": true},
		},
		"a return of a function literal": {
			`if root.Name=="canary" { defer func() { return }() }` + load,
			map[string]bool{"canary": true, "api": true},
		},
		"a return in a loop that may not run": {
			`for range items() { if root.Name=="canary" { return nil } }` + load,
			map[string]bool{"canary": true, "api": true},
		},
		"a label a goto reaches past the return": {
			`if unknown() { goto serve }
 if root.Name=="canary" { return nil }
serve:
 cfg,err:=config.LoadReach(nil,root.Config)
 use(cfg.GetSecretStore())
 return err
}`,
			map[string]bool{"canary": true, "api": true},
		},
	} {
		files := parseGoFiles(t, "package cmd\nfunc runRoot(ctx any,deps any,root rootSpec)error{\n"+tc.body)
		for root, want := range tc.reads {
			got := topLevelReads(runRootConfigReadsOfFor(files, map[string]bool{"CanaryConfig": true}, root)[rootConfigInput])
			if (len(got) == 1 && got[0] == "SecretStore") != want || (!want && len(got) != 0) {
				t.Errorf("%s: root %s reads %v of the root config, want SecretStore read: %v", name, root, got, want)
			}
		}
	}
}

// config.Validate over a loaded config runs what the load already ran and
// demands no field, so it adds nothing to the reach. A config handed to any
// other function forge does not read is still all of it.
func TestProcessReadsValidatingAConfigReadsNothing(t *testing.T) {
	files := parseGoFiles(t, `package cmd
func runRoot(ctx any,deps any,root rootSpec)error{
 cfg,err:=config.LoadReach(nil,root.Config)
 if err:=config.Validate(cfg);err!=nil {return err}
 if err:=config.ValidateCanaryConfig(root.Configs.CanaryConfig);err!=nil {return err}
 use(cfg.GetPort())
 return err
}`)
	inputs := map[string]bool{"CanaryConfig": true}
	reads := runRootConfigReadsOfFor(files, inputs, "api")
	if got := topLevelReads(reads[rootConfigInput]); len(got) != 1 || got[0] != "Port" {
		t.Errorf("root config reads = %v, want Port alone", got)
	}
	if reads["CanaryConfig"] != nil {
		t.Errorf("CanaryConfig reads = %v, want none", topLevelReads(reads["CanaryConfig"]))
	}
	other := parseGoFiles(t, `package cmd
func runRoot(ctx any,deps any,root rootSpec)error{
 cfg,err:=config.LoadReach(nil,root.Config)
 use(err)
 return policy.Validate(cfg)
}`)
	if r := runRootConfigReadsOfFor(other, nil, "api")[rootConfigInput]; r == nil || !r.whole {
		t.Errorf("a config handed to another package's Validate must stay whole: %+v", r)
	}
}
