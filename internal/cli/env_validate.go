package cli

// `forge env validate`: an env's declaration checked offline.
//
// An env declared by a document (deploy/envs/<env>.yaml) had no check short of
// a command that does something with it: `forge env render` requires a
// forge.yaml, which an observe-only repo (`forge project new --kind observe`)
// does not have, and `forge obs init` registers the env with a control plane.
// So a heartbeat added by hand to a document was first validated by a
// command that also signed in and changed something.
//
// This is the same read every command makes of the env (RenderKCL: the
// document validated against the env schema and lowered, or the KCL
// evaluated, then parsed into the entity model with the render's own
// refusals), plus the hosted admission preflight `env render` prints. It
// contacts nothing: no control plane, no registry, no cluster.
//
// An env named only by forge.yaml's legacy `envs:` shorthand (a brownfield
// project that switched on monitoring before env documents existed) has no
// render to run: its declaration is forge.yaml itself, lowered through the
// env-declaration seam (declareEnv), which is also what refuses an env
// declared in two places.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/envdoc"
	"github.com/reliant-labs/forge/internal/schemagen"
)

// envValidation is one env's result, and one entry of `--json`'s "envs".
type envValidation struct {
	Env string `json:"env"`
	// DeclaredBy is the file that declares the env, relative to the project:
	// its env document, its deploy/kcl/<env>/main.k, or "forge.yaml" for an
	// env only forge.yaml's legacy `envs:` names.
	DeclaredBy string `json:"declared_by"`
	Valid      bool   `json:"valid"`
	// Errors are why it is not, each as the render reports it (a schema
	// error names the field's path).
	Errors []string `json:"errors"`
	// Workloads is how many workloads the declaration binds; 0 when invalid.
	Workloads int `json:"workloads"`
	// Notes are facts about a valid declaration worth acting on, such as a
	// legacy forge.yaml `envs:` entry that declares no workloads.
	Notes []string `json:"notes,omitempty"`
}

// envValidateReport is `forge env validate --json`.
type envValidateReport struct {
	Valid bool            `json:"valid"`
	Envs  []envValidation `json:"envs"`
	// ConfigErrors are why the project's forge.yaml does not load. Its
	// `envs:` cannot be read then, so the report is not valid.
	ConfigErrors []string `json:"config_errors,omitempty"`
}

func newEnvValidateCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "validate [<env>...]",
		Short: "Check env declarations offline (an env document's schema and lowering, or its KCL), with no forge.yaml or control plane",
		Long: `Check each env's declaration the way every command reads it, and contact nothing.

For an env document (deploy/envs/<env>.yaml, .yml or .json) that is its
apiVersion and env name, the env schema (` + "`forge project schema env`" + `), the
lowering a KCL render would apply, and the entity model the document becomes;
for a KCL env, the evaluation of deploy/kcl/<env>/main.k. Then the render's
own refusals, and for an env with hosted workloads the control plane's
admission rules, checked here. An env forge.yaml names under its legacy
` + "`envs:`" + ` shorthand is checked too: its name, its ` + "`monitoring:`" + ` block, and that
nothing else declares it. An env declared in two places is reported.

No forge.yaml is needed: an observe-only repo (forge project new --kind
observe) is found by its deploy/envs/. With no argument every declared env is
checked; a path to a document checks that file. A document in deploy/envs/ is
checked exactly as its env is by name (an env also declared in KCL is
refused); any other file, a draft, gets the same checks and refusals as a
document of this project.

Exit codes: 0 every env checked is valid; 1 at least one is not (each error
names the file and the field); 2 there is no env to check.`,
		Example: `  ` + Name() + ` env validate                         # every env this repo declares
  ` + Name() + ` env validate prod
  ` + Name() + ` env validate deploy/envs/prod.yaml   # one document, by path
  ` + Name() + ` env validate --json                  # {valid, envs: [{env, declared_by, valid, errors, workloads}]}`,
		RunE: func(cmd *cobra.Command, args []string) error {
			projectDir, err := envValidateRoot()
			if err != nil {
				return err
			}
			return runEnvValidate(cmd.Context(), cmd.OutOrStdout(), projectDir, args, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print {valid, envs: [{env, declared_by, valid, errors, workloads}]}")
	return cmd
}

// envValidateRoot is the project: forge.yaml's directory, walking up, else
// the nearest directory holding deploy/envs/ (a repo with no forge.yaml).
func envValidateRoot() (string, error) {
	if dir, err := cmdutil.FindProjectRoot(); err != nil {
		return "", err
	} else if dir != "" {
		return dir, nil
	}
	start, err := cmdutil.ResolutionRoot()
	if err != nil {
		return "", err
	}
	return envDocumentRoot(start), nil
}

func runEnvValidate(ctx context.Context, out io.Writer, projectDir string, args []string, asJSON bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	report := envValidateReport{Valid: true, Envs: []envValidation{}}
	cfg, cfgErr := envValidateConfig(projectDir)
	if cfgErr != nil {
		report.Valid = false
		report.ConfigErrors = splitValidationErrors(cfgErr)
	}
	targets := args
	if len(targets) == 0 {
		envs, err := ListEnvs(projectDir)
		if err != nil {
			return err
		}
		targets = mergeEnvNames(envs, cfgEnvs(cfg))
	}
	if len(targets) == 0 && cfgErr == nil {
		return &exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("no env to validate in %s: no env document (%s/<env>.yaml), no deploy/kcl/<env>/main.k and no forge.yaml envs:", projectDir, envdoc.Dir)}
	}
	for _, t := range targets {
		var v envValidation
		if isEnvDocumentPath(t) {
			v = validateEnvDocumentFile(ctx, projectDir, cfg, t)
		} else {
			v = validateEnv(ctx, projectDir, cfg, t)
		}
		report.Valid = report.Valid && v.Valid
		report.Envs = append(report.Envs, v)
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		writeEnvValidateReport(out, report)
	}
	if !report.Valid {
		var bad []string
		if len(report.ConfigErrors) > 0 {
			bad = append(bad, defaultProjectConfigFile)
		}
		for _, v := range report.Envs {
			if !v.Valid {
				bad = append(bad, v.Env)
			}
		}
		return &exitCodeError{code: exitWrong, verdict: true, msg: "not valid: " + strings.Join(bad, ", ")}
	}
	return nil
}

// isEnvDocumentPath reports whether an argument names a file rather than an
// env: env names never hold a path separator or a document's extension.
func isEnvDocumentPath(arg string) bool {
	if strings.ContainsAny(arg, `/\`) {
		return true
	}
	switch filepath.Ext(arg) {
	case ".yaml", ".yml", ".json":
		return true
	}
	return false
}

// envValidateConfig reads the project's forge.yaml, or nil when it has none
// (an observe-only repo). It is read only for its `envs:`; a forge.yaml that
// does not load is an error, because the envs it declares cannot be known.
func envValidateConfig(projectDir string) (*config.ProjectConfig, error) {
	cfg, err := loadProjectConfigFrom(filepath.Join(projectDir, defaultProjectConfigFile))
	if errors.Is(err, ErrProjectConfigNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s does not load, so the envs it declares cannot be checked: %w", defaultProjectConfigFile, err)
	}
	return cfg, nil
}

// cfgEnvs is forge.yaml's `envs:`, or nil with no forge.yaml.
func cfgEnvs(cfg *config.ProjectConfig) []string {
	if cfg == nil {
		return nil
	}
	return cfg.Envs
}

// mergeEnvNames is the sorted union of env names.
func mergeEnvNames(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, e := range list {
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	sort.Strings(out)
	return out
}

// validateEnv checks one env by name: where it is declared (the seam every
// `forge obs` verb resolves it through, which refuses an env declared twice),
// then the render every command uses.
func validateEnv(ctx context.Context, projectDir string, cfg *config.ProjectConfig, env string) envValidation {
	v := envValidation{Env: env}
	docPath, err := envdoc.Path(projectDir, env)
	if err != nil {
		v.Errors = []string{err.Error()}
		return v
	}
	_, mainK := envEntrypoint(projectDir, "deploy/kcl", env)
	switch {
	case docPath != "":
		v.DeclaredBy = envDocumentRel(projectDir, env)
	case fileExists(mainK):
		v.DeclaredBy = filepath.ToSlash(filepath.Join("deploy", "kcl", env, "main.k"))
	case cfg.DeclaresEnv(env):
		v.DeclaredBy = defaultProjectConfigFile
	default:
		known, _ := ListEnvs(projectDir)
		known = mergeEnvNames(known, cfgEnvs(cfg))
		v.Errors = []string{fmt.Sprintf("env %q is not declared here: no %s/%s.yaml, no deploy/kcl/%s/main.k and not in forge.yaml envs: (declared: %s)",
			env, envdoc.Dir, env, env, emptyListOr(known, "none"))}
		return v
	}
	if cfg != nil {
		decl, err := declareEnv(projectDir, cfg, env)
		if err != nil {
			v.Errors = splitValidationErrors(err)
			return v
		}
		if decl.Source == envDeclYAML {
			return validateYAMLEnv(v, cfg)
		}
	}
	entities, err := RenderKCL(ctx, projectDir, env)
	if err != nil {
		v.Errors = splitValidationErrors(err)
		return v
	}
	return finishEnvValidation(v, env, entities)
}

// validateYAMLEnv finishes an env only forge.yaml's legacy `envs:` declares.
// forge.yaml loaded, so its name and `monitoring:` block passed the config's
// own checks (validateBrownfield); what is left is to say what it declares.
func validateYAMLEnv(v envValidation, cfg *config.ProjectConfig) envValidation {
	v.Valid, v.Errors = true, []string{}
	v.Notes = append(v.Notes, "declared by forge.yaml's legacy envs: shorthand, which declares no workloads; "+
		"an env document (deploy/envs/"+v.Env+".yaml, `forge project schema env`) is the current form")
	switch m := cfg.Monitoring; {
	case m == nil || !m.Enabled:
		v.Notes = append(v.Notes, "monitoring is off (forge.yaml has no monitoring: block switched on), so this env declares nothing forge acts on")
	case strings.TrimSpace(m.Endpoint) != "":
		v.Notes = append(v.Notes, "monitoring exports to the self-hosted endpoint "+strings.TrimSpace(m.Endpoint))
	default:
		v.Notes = append(v.Notes, "monitoring is on, on the control plane "+monitoringControlPlane(m))
	}
	return v
}

// validateEnvDocumentFile checks a document named by path: the env is its
// file name, as for one under deploy/envs/.
//
// A document in the project's deploy/envs/ IS that env's declaration, so it
// is checked by name, through the one read every command makes of the env —
// including its refusal of an env both a document and KCL declare, and of two
// documents for one env. Any other file (a draft not yet moved into place)
// declares nothing, so it gets the document's own checks and lowering, then
// the render's post-parse refusals (finishRender) against this project.
func validateEnvDocumentFile(ctx context.Context, projectDir string, cfg *config.ProjectConfig, path string) envValidation {
	env := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if isProjectEnvDocument(projectDir, path) {
		return validateEnv(ctx, projectDir, cfg, env)
	}
	v := envValidation{Env: env, DeclaredBy: filepath.ToSlash(path)}
	if rel, err := filepath.Rel(projectDir, absPath(path)); err == nil && !strings.HasPrefix(rel, "..") {
		v.DeclaredBy = filepath.ToSlash(rel)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		v.Errors = []string{err.Error()}
		return v
	}
	doc, err := envdoc.Parse(raw, filepath.Ext(path) == ".json")
	if err == nil {
		err = envdoc.Check(doc, env)
	}
	if err == nil {
		err = envdoc.Lower(doc, envdoc.Options{})
	}
	var entities *KCLEntities
	if err == nil {
		var b []byte
		if b, err = json.Marshal(map[string]any{"output": doc}); err == nil {
			entities, err = parseKCLEntities(b)
		}
	}
	if err == nil {
		err = finishRender(projectDir, env, entities)
	}
	if err != nil {
		v.Errors = splitValidationErrors(err)
		return v
	}
	return finishEnvValidation(v, env, entities)
}

// isProjectEnvDocument reports whether path is an env document in
// projectDir's deploy/envs/: a file envdoc reads as an env's declaration.
func isProjectEnvDocument(projectDir, path string) bool {
	switch filepath.Ext(path) {
	case ".yaml", ".yml", ".json":
	default:
		return false
	}
	dir := filepath.Dir(absPath(path))
	envsDir := filepath.Join(projectDir, envdoc.Dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if resolved, err := filepath.EvalSymlinks(envsDir); err == nil {
		envsDir = resolved
	}
	return dir == envsDir
}

// finishEnvValidation adds the hosted admission check (what `env render`
// prints under "hosted") to an env that rendered.
func finishEnvValidation(v envValidation, env string, e *KCLEntities) envValidation {
	if e != nil && e.HasHosted() {
		group, err := buildHostedGroup(env, e)
		if err == nil && group != nil {
			group.Hosted = &deploytarget.HostedTarget{PushBase: platformPushBase(e)}
			_, err = deploytarget.PreflightHosted(*group)
		}
		if err != nil {
			v.Errors = append(v.Errors, "the control plane would refuse this env's hosted workloads: "+err.Error())
			return v
		}
	}
	v.Valid = true
	v.Errors = []string{}
	if e != nil {
		v.Workloads = len(e.Workloads)
	}
	return v
}

// splitValidationErrors is err as one entry per problem: a schema check's
// every failing field ("workloads[1].runtime.type: …"), else each line.
func splitValidationErrors(err error) []string {
	var schemaErrs schemagen.Errors
	if errors.As(err, &schemaErrs) {
		out := make([]string, len(schemaErrs))
		for i, e := range schemaErrs {
			out[i] = e.Error()
		}
		return out
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(err.Error()), "\n") {
		if line = strings.TrimRight(line, " "); strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		out = []string{err.Error()}
	}
	return out
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

func writeEnvValidateReport(w io.Writer, r envValidateReport) {
	if len(r.ConfigErrors) > 0 {
		fmt.Fprintf(w, "FAIL  %s\n", defaultProjectConfigFile)
		for _, e := range r.ConfigErrors {
			fmt.Fprintf(w, "        %s\n", e)
		}
	}
	envs := append([]envValidation(nil), r.Envs...)
	sort.SliceStable(envs, func(i, j int) bool { return envs[i].Env < envs[j].Env })
	for _, v := range envs {
		where := v.DeclaredBy
		if where == "" {
			where = "(no declaration)"
		}
		if v.Valid {
			fmt.Fprintf(w, "ok    %s  %s  (%d workload(s))\n", v.Env, where, v.Workloads)
			for _, n := range v.Notes {
				fmt.Fprintf(w, "        note: %s\n", n)
			}
			continue
		}
		fmt.Fprintf(w, "FAIL  %s  %s\n", v.Env, where)
		for _, e := range v.Errors {
			fmt.Fprintf(w, "        %s\n", e)
		}
	}
	if r.Valid {
		fmt.Fprintln(w, "every env is valid (checked offline: nothing was contacted)")
	}
}
