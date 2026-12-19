package cli

// `forge evals`: offline evals, the general verb (docs/proposals/
// llm-agent-observability.md §6.4, decision 10). One evals model with ML:
// the same forge.EvalSuite, the same forge.eval-results/v1 and
// forge.eval-verdict/v1 documents and the same eval:<suite> gate as `forge ml
// eval`, with the subject widened from a model to an app's release and a
// Change variant (a prompt), and datasets as versioned items.
//
//	forge evals run     <env> --suite <s> [--release <v>] [--change <key=variant>]
//	forge evals check   <env> --suite <s> --candidate <f> --baseline <f|env> [--json]
//	forge evals record  <env> --verdict <f> [--release <v>]
//	forge evals dataset digest|add <file>
//
// `forge ml eval` stays: its three verbs are these, with --endpoint required
// on run (a model release is always judged through its endpoint).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/mleval"
	"github.com/reliant-labs/forge/internal/obsout"
)

// schemaEvalDataset names `forge evals dataset --json`'s document.
const schemaEvalDataset = "forge.eval-dataset-info/v1"

func newEvalsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "evals",
		Short: "Offline evals for LLM apps and models: run a suite, judge candidate against baseline, record the verdict, version datasets",
		Long: `Offline evals against an eval suite declared on the env's Bundle (` + "`evals`" + `).

The subject of a run is what it evaluated: a model (by digest), an app's
release (--release), or a Change variant such as a prompt (--change
key=variant). Candidate and baseline are judged per item on the same dataset.

  run      runs the suite's harness, as a Job in the env's cluster (harness.image)
           or as a command here (harness.exec, e.g. in CI), and saves its
           per-item results (forge.eval-results/v1 JSONL)
  check    compares a candidate's results with a baseline's: exit 0 pass,
           1 regressed, 2 not proven
  record   sends a verdict to the env's control plane, against its subject
  dataset  versions an eval set: its digest, and items appended to it

The verdict is a gate named ` + "`eval:<suite>`" + `. It is shown on every promotion plan
and blocks a promotion only where the env names it in
delivery_policy.required_gates:

  ` + Name() + ` evals run staging --suite support --release v1.5.0 --change support-system-prompt=v4
  ` + Name() + ` evals check staging --suite support --candidate .forge/evals/staging/support/latest.jsonl --baseline prod --json > verdict.json
  ` + Name() + ` env deploy prod v1.5.0 --gate verdict.json

` + "`" + Name() + ` ml eval` + "`" + ` is the same three verbs, for a model release.`,
	}
	cmd.AddCommand(newEvalsRunCmd(), newEvalsCheckCmd(), newEvalsRecordCmd(), newEvalsDatasetCmd())
	return cmdutil.StrictGroup(cmd)
}

func newEvalsRunCmd() *cobra.Command {
	o := mlEvalRunOptions{}
	cmd := &cobra.Command{
		Use:   "run <env> --suite <suite> [--endpoint <url>] [--release <v>] [--change <key=variant>]",
		Short: "Run an eval suite's harness (a Job, or a command here) and save its per-item results",
		Long: `Run the suite's harness and save the per-item results it prints.

A harness with ` + "`image`" + ` runs as a Kubernetes Job in the env's cluster (the
kube context is the harness's ` + "`cluster`" + `, else --context, else the current
one). A harness with ` + "`exec`" + ` runs as a command in the project directory, with
no shell: an LLM app's eval in CI. A path eval set present in the project is
checked against the suite's eval_set_sha256 first.

The harness gets FORGE_EVAL_ENDPOINT, FORGE_EVAL_SET, FORGE_EVAL_SET_DIGEST,
FORGE_EVAL_SUITE, FORGE_EVAL_MODEL and FORGE_EVAL_MODEL_DIGEST, and the
subject: FORGE_EVAL_RELEASE, FORGE_EVAL_RELEASE_DIGEST, FORGE_EVAL_CHANGE_KEY
and FORGE_EVAL_CHANGE_VARIANT when set. It prints forge.eval-results/v1 JSONL
between the lines
  ` + mleval.BeginMarker + `
  ` + mleval.EndMarker + `
on stdout. forge records --release and --change in the results' header (and
refuses results whose header names another), then saves them to
.forge/evals/<env>/<suite>/<run>.jsonl and latest.jsonl (or --out), which
` + "`evals check --baseline <env>`" + ` reads.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.stdout, o.stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
			return runMLEvalRun(cmd.Context(), args[0], o)
		},
	}
	addEvalRunFlags(cmd, &o)
	return cmd
}

func newEvalsCheckCmd() *cobra.Command {
	cmd := newMLEvalCheckCmd()
	cmd.Long = strings.ReplaceAll(cmd.Long, "`ml eval run`", "`evals run`")
	return cmd
}

func newEvalsRecordCmd() *cobra.Command {
	cmd := newMLEvalRecordCmd()
	cmd.Short = "Send an eval verdict to the env's control plane, against its subject (a model, a release or a Change variant)"
	cmd.Long = strings.ReplaceAll(cmd.Long, "`ml eval check`", "`evals check`")
	return cmd
}

// ─── datasets ───────────────────────────────────────────────────────────────

// evalDatasetDoc is the forge.eval-dataset-info/v1 document.
type evalDatasetDoc struct {
	obsout.Head
	Path string `json:"path"`
	// Digest is the dataset's version, "sha256:<hex>".
	Digest string `json:"digest,omitempty"`
	// EvalSetSHA256 is Digest as EvalSuite.eval_set_sha256 takes it.
	EvalSetSHA256 string   `json:"eval_set_sha256,omitempty"`
	Items         int      `json:"items"`
	Segments      []string `json:"segments,omitempty"`
	// Added is the item `dataset add` appended; PreviousDigest the version
	// before it.
	Added          string `json:"added,omitempty"`
	PreviousDigest string `json:"previous_digest,omitempty"`
}

func newEvalsDatasetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dataset",
		Short: "Version an eval set: its content digest, and items appended to it",
		Long: `An eval set is a dataset: a JSONL file of items, each with a unique item_id,
an input, an optional expected output, metadata and segments, after an
optional {"schema":"` + mleval.DatasetSchema + `"} header line. Its version is
the sha256 of its bytes, which a suite pins as eval_set_sha256, so results are
always paired on exactly the items they were produced on.

  digest  validates a dataset and prints its version
  add     appends one item, never rewriting an earlier one, and prints the
          new version to pin`,
	}
	cmd.AddCommand(newEvalsDatasetDigestCmd(), newEvalsDatasetAddCmd())
	return cmdutil.StrictGroup(cmd)
}

func newEvalsDatasetDigestCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "digest <dataset.jsonl>",
		Short: "Validate a dataset and print its version (the eval_set_sha256 to pin)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			doc := evalDatasetDoc{Path: args[0]}
			err := evalDatasetDigest(&doc)
			return emitEvalDataset(cmd.OutOrStdout(), doc, err, jsonOut)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print a "+schemaEvalDataset+" document")
	return cmd
}

func evalDatasetDigest(doc *evalDatasetDoc) error {
	data, err := os.ReadFile(doc.Path)
	if err != nil {
		return exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	ds, err := mleval.ParseDataset(data)
	if err != nil {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %v", doc.Path, err)}
	}
	fillEvalDatasetDoc(doc, ds)
	return nil
}

func fillEvalDatasetDoc(doc *evalDatasetDoc, ds mleval.Dataset) {
	doc.Digest, doc.EvalSetSHA256 = ds.Digest, strings.TrimPrefix(ds.Digest, "sha256:")
	doc.Items, doc.Segments = len(ds.Items), ds.Segments()
}

type evalDatasetAddOptions struct {
	id, input, expected, metadata, source string
	segments                              []string
	jsonOut                               bool
}

func newEvalsDatasetAddCmd() *cobra.Command {
	o := evalDatasetAddOptions{}
	cmd := &cobra.Command{
		Use:   "add <dataset.jsonl> --id <item id> --input <json|text>",
		Short: "Append one item to a dataset (creating it if absent) and print the new version",
		Long: `Append one item to a dataset and print the new version to pin as the suite's
eval_set_sha256. --input, --expected and --metadata take JSON; text that is not
JSON is stored as a string. An item_id the dataset already holds is refused:
an item is never rewritten, so an earlier version's results stay comparable.
A dataset that does not exist yet is created with a header line.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			doc := evalDatasetDoc{Path: args[0]}
			err := evalDatasetAdd(&doc, o)
			return emitEvalDataset(cmd.OutOrStdout(), doc, err, o.jsonOut)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.id, "id", "", "the item's id, unique in the dataset")
	f.StringVar(&o.input, "input", "", "the item's input: JSON (a string, messages, variables) or text")
	f.StringVar(&o.expected, "expected", "", "the expected output, if any: JSON or text")
	f.StringVar(&o.metadata, "metadata", "", "the item's metadata, a JSON object")
	f.StringSliceVar(&o.segments, "segment", nil, "a segment the item belongs to (repeatable)")
	f.StringVar(&o.source, "source", "api", "where the item came from: file, api, or trace:<trace id>")
	f.BoolVar(&o.jsonOut, "json", false, "print a "+schemaEvalDataset+" document")
	_ = cmd.MarkFlagRequired("id")
	_ = cmd.MarkFlagRequired("input")
	return cmd
}

func evalDatasetAdd(doc *evalDatasetDoc, o evalDatasetAddOptions) error {
	it := mleval.DatasetItem{ID: o.id, Input: jsonOrText(o.input), Segments: o.segments, Source: o.source}
	if o.expected != "" {
		it.Expected = jsonOrText(o.expected)
	}
	if o.metadata != "" {
		var probe map[string]any
		if err := json.Unmarshal([]byte(o.metadata), &probe); err != nil {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--metadata is not a JSON object: %v", err)}
		}
		it.Metadata = json.RawMessage(o.metadata)
	}
	data, err := os.ReadFile(doc.Path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		head, _ := json.Marshal(mleval.DatasetHeader{Schema: mleval.DatasetSchema,
			Name: strings.TrimSuffix(filepath.Base(doc.Path), filepath.Ext(doc.Path))})
		head = append(head, '\n')
		data = head
	case err != nil:
		return exitCodeError{code: exitUndetermined, msg: err.Error()}
	default:
		doc.PreviousDigest = mleval.DatasetDigest(data)
	}
	next, err := mleval.AppendItem(data, it)
	if err != nil {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %v", doc.Path, err)}
	}
	ds, err := mleval.ParseDataset(next)
	if err != nil {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %v", doc.Path, err)}
	}
	if dir := filepath.Dir(doc.Path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := atomicfile.WriteFile(doc.Path, next, 0o644); err != nil {
		return err
	}
	doc.Added = o.id
	fillEvalDatasetDoc(doc, ds)
	return nil
}

// jsonOrText is s as JSON when it is JSON, else s as a JSON string.
func jsonOrText(s string) json.RawMessage {
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(s)
	return b
}

func emitEvalDataset(w io.Writer, doc evalDatasetDoc, err error, jsonOut bool) error {
	doc.Stamp(schemaEvalDataset, err)
	if jsonOut {
		return errors.Join(err, writeJSONDocument(w, doc))
	}
	if err != nil {
		return err
	}
	if doc.Added != "" {
		fmt.Fprintf(w, "added %s to %s: %d item(s), version %s\n", doc.Added, doc.Path, doc.Items, doc.Digest)
	} else {
		fmt.Fprintf(w, "%s: %d item(s), version %s\n", doc.Path, doc.Items, doc.Digest)
	}
	if len(doc.Segments) > 0 {
		fmt.Fprintf(w, "  segments: %s\n", strings.Join(doc.Segments, ", "))
	}
	fmt.Fprintf(w, "  pin it: eval_set_sha256 = %q\n", doc.EvalSetSHA256)
	return nil
}
