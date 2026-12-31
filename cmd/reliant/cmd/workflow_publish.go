// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	enginev1 "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/workflow/definitionindex"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

func newWorkflowPublishCmd() *cobra.Command {
	var (
		name           string
		promote        []string
		description    string
		idempotencyKey string
		version        int32
		validateOnly   bool
		jsonOutput     bool
	)
	cmd := &cobra.Command{
		Use:   "publish <dir-or-file>",
		Short: "Publish a workflow to your organization's workflow catalog",
		Long: `Publishes a workflow, with the child workflows it runs and the presets it
applies, as the next immutable version in your organization's published
workflow catalog (Reliant Engine). A run started from the catalog is pinned
to one version: "name" runs the newest version that is not deprecated,
"name@v3" that version, and "name@prod" the version the label "prod" points at.

The argument is a project directory (its .reliant/workflows and
.reliant/presets are published), a workflows directory, or one workflow file.
--name names the root workflow when the bundle holds more than one.

Publishing content identical to the newest version returns that version.
--validate runs the publish gate without publishing.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			bundle, err := readPublishBundle(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			conn, err := cliconn.ResolveConnection(cmd)
			if err != nil {
				return err
			}
			client := enginev1connect.NewEngineWorkflowServiceClient(conn.HTTPClient(), conn.ServerURL)
			out := cmd.OutOrStdout()
			if validateOnly {
				resp, err := client.ValidateWorkflow(cmd.Context(), connect.NewRequest(&enginev1.ValidateWorkflowRequest{Name: name, Bundle: bundle}))
				if err != nil {
					return err
				}
				return printPublishValidation(out, resp.Msg, jsonOutput)
			}
			req := &enginev1.PublishWorkflowRequest{Name: name, Bundle: bundle, Promote: promote, Description: description}
			if idempotencyKey != "" {
				req.IdempotencyKey = &idempotencyKey
			}
			if version > 0 {
				req.Version = &version
			}
			resp, err := client.PublishWorkflow(cmd.Context(), connect.NewRequest(req))
			if err != nil {
				return err
			}
			if jsonOutput {
				return writeProtoJSON(out, resp.Msg)
			}
			v := resp.Msg.GetVersion()
			verb := "Published"
			if !resp.Msg.GetCreated() {
				verb = "Unchanged:"
			}
			fmt.Fprintf(out, "%s %s@v%d (%s)\n", verb, v.GetName(), v.GetVersion(), v.GetVersionId())
			if len(v.GetLabels()) > 0 {
				fmt.Fprintf(out, "Labels: %s\n", strings.Join(v.GetLabels(), ", "))
			}
			if len(v.GetRequiresMachine()) > 0 {
				fmt.Fprintf(out, "Needs a machine: %s\n", strings.Join(v.GetRequiresMachine(), "; "))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The root workflow's name (required when the bundle holds more than one workflow)")
	cmd.Flags().StringSliceVar(&promote, "promote", nil, "Point these labels (such as prod) at the published version")
	cmd.Flags().StringVar(&description, "description", "", "A note recorded on the version")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Make a retry return the version the first attempt published (24 hours)")
	cmd.Flags().Int32Var(&version, "version", 0, "Publish only as this version: the next one, or an existing one with exactly this content")
	cmd.Flags().BoolVar(&validateOnly, "validate", false, "Run the publish gate without publishing")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Output in JSON format")
	return cmd
}

// readPublishBundle reads what `workflow publish` uploads, by the same rule a
// project's checkout is indexed by (definitionindex).
func readPublishBundle(ctx context.Context, arg string) (*enginev1.WorkflowBundle, error) {
	info, err := os.Stat(arg)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(arg)
		if err != nil {
			return nil, err
		}
		return &enginev1.WorkflowBundle{Workflows: []*enginev1.WorkflowFile{{Path: filepath.Base(arg), Content: string(data)}}}, nil
	}
	var catalog *definitionindex.Catalog
	if st, err := os.Stat(filepath.Join(arg, filepath.FromSlash(workflowref.Dir))); err == nil && st.IsDir() {
		// A project directory: its workflows and presets.
		catalog, err = definitionindex.ReadDir(ctx, arg, nil)
		if err != nil {
			return nil, err
		}
	} else {
		// A workflows directory.
		catalog, err = definitionindex.Read(ctx, []definitionindex.Source{{Workflows: os.DirFS(arg)}})
		if err != nil {
			return nil, err
		}
	}
	bundle := &enginev1.WorkflowBundle{}
	for _, w := range catalog.Workflows {
		bundle.Workflows = append(bundle.Workflows, &enginev1.WorkflowFile{
			Path: strings.TrimPrefix(w.RelativePath, workflowref.Dir+"/"), Content: string(w.Content),
		})
	}
	for _, p := range catalog.Presets {
		bundle.Presets = append(bundle.Presets, &enginev1.WorkflowFile{
			Path: strings.TrimPrefix(p.RelativePath, definitionindex.PresetsDir+"/"), Content: string(p.Content),
		})
	}
	if len(bundle.Workflows) == 0 {
		return nil, fmt.Errorf("%s holds no workflow", arg)
	}
	return bundle, nil
}

func printPublishValidation(out io.Writer, v *enginev1.ValidateWorkflowResponse, jsonOutput bool) error {
	if jsonOutput {
		return writeProtoJSON(out, v)
	}
	if !v.GetValid() {
		for _, p := range v.GetProblems() {
			fmt.Fprintf(out, "✗ %s\n", p)
		}
		return fmt.Errorf("the workflow cannot be published")
	}
	fmt.Fprintf(out, "✓ %s would publish (bundle %s, %d bytes)\n", v.GetName(), v.GetBundleHash(), v.GetSizeBytes())
	if len(v.GetRequiresMachine()) > 0 {
		fmt.Fprintf(out, "Needs a machine: %s\n", strings.Join(v.GetRequiresMachine(), "; "))
	}
	return nil
}

// writeProtoJSON prints m in the API's JSON form, with the proto's field names.
func writeProtoJSON(out io.Writer, m proto.Message) error {
	b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(m)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(b))
	return err
}
