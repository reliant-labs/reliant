package cli

// `forge ml model push`: pack a directory of model files as a ModelPack OCI
// artifact (internal/modelpack), push it, and print the digest-pinned
// reference a forge.Model declares as its `ref`. The declaration is the
// source of truth: every release cut records that digest in the ledger
// (release_models.go), so nothing here writes state.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"oras.land/oras-go/v2/content"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/modelpack"
)

func newMLModelCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "model",
		Short: "Models as release artifacts: push a model directory as a ModelPack OCI artifact",
	}
	cmd.AddCommand(newMLModelPushCmd())
	return cmdutil.StrictGroup(cmd)
}

type mlModelPushOptions struct {
	name       string
	repository string
	jsonOut    bool
}

// mlModelPushResult is the `forge ml model push --json` document. Keys are
// only ever added.
type mlModelPushResult struct {
	Name       string           `json:"name"`
	Repository string           `json:"repository"`
	Digest     string           `json:"digest"`
	Ref        string           `json:"ref"`
	Format     string           `json:"format,omitempty"`
	Files      []modelpack.File `json:"files"`
	Warnings   []string         `json:"warnings,omitempty"`
}

// mlModelTarget opens the registry repository a model is pushed to. A seam:
// tests push into an in-memory store.
var mlModelTarget = func(repository string) (content.Storage, error) {
	return modelpack.NewRepository(repository)
}

var mlModelNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func newMLModelPushCmd() *cobra.Command {
	o := mlModelPushOptions{}
	cmd := &cobra.Command{
		Use:   "push <dir>",
		Short: "Pack a model directory as a ModelPack OCI artifact, push it, and print its digest-pinned ref",
		Long: `Pack a directory of model files (weights, tokenizer, config, chat template) as
a ModelPack-style OCI artifact, one layer per file, push it to --repository, and
print the digest-pinned reference. The digest is the model's identity: put the
reference in the env's forge.Model {name = "<name>", ref = "<ref>"}, and every
release cut records it in the release ledger, promoted by digest like an image.

The manifest is a pure function of the files (no timestamp), so pushing an
unchanged directory prints the same digest, and an unchanged weight shard is
the same blob across versions. Dot-files and dot-directories are skipped; a
symlink is refused. Pickle formats (.bin, .pt, .pth, .pkl, .ckpt) run code when
loaded: they are pushed with a warning, and safetensors is preferred.

Credentials are docker's (docker login, or a credential helper).

  --name        the forge.Model name this push is for (required)
  --repository  the OCI repository to push to, with no tag or digest (required)
  --json        print the result document on stdout and nothing else

Exit codes: 0 pushed; 1 bad input or a failed push.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMLModelPush(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], o)
		},
	}
	cmd.Flags().StringVar(&o.name, "name", "", "The forge.Model name this push is for")
	cmd.Flags().StringVar(&o.repository, "repository", "", "OCI repository to push to (no tag or digest)")
	cmd.Flags().BoolVar(&o.jsonOut, "json", false, "Print the result document on stdout and nothing else")
	return cmd
}

func runMLModelPush(ctx context.Context, stdout, stderr io.Writer, dir string, o mlModelPushOptions) error {
	if !mlModelNameRE.MatchString(o.name) || len(o.name) > 63 {
		return fmt.Errorf("--name %q must be an RFC-1123 label: the forge.Model name", o.name)
	}
	repository := strings.TrimSpace(o.repository)
	if repository == "" {
		return fmt.Errorf("--repository is required: the OCI repository to push the model to (e.g. registry.example/acme/models/%s)", o.name)
	}
	p, err := modelpack.Read(dir, o.name)
	if err != nil {
		return fmt.Errorf("read model %s: %w", dir, err)
	}
	var warnings []string
	if pickles := p.Pickles; len(pickles) > 0 {
		warnings = append(warnings, fmt.Sprintf("%s: a pickle format runs code when it is loaded; prefer safetensors", strings.Join(pickles, ", ")))
	}
	if !o.jsonOut {
		for _, w := range warnings {
			fmt.Fprintf(stderr, "warning: %s\n", w)
		}
	}
	target, err := mlModelTarget(repository)
	if err != nil {
		return err
	}
	desc, err := modelpack.Push(ctx, target, p)
	if err != nil {
		return fmt.Errorf("push model %s to %s: %w", o.name, repository, err)
	}
	res := mlModelPushResult{Name: o.name, Repository: repository, Digest: desc.Digest.String(), Ref: repository + "@" + desc.Digest.String(), Format: p.Format, Files: p.Files, Warnings: warnings}
	if o.jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	fmt.Fprintf(stdout, "Pushed model %s (%d files) to %s\n", o.name, len(p.Files), repository)
	fmt.Fprintf(stdout, "  digest: %s\n", res.Digest)
	fmt.Fprintf(stdout, "\nDeclare it in the env's KCL:\n  forge.Model {name = %q, ref = %q}\n", o.name, res.Ref)
	return nil
}
