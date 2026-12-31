// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
)

// execute runs args against a tree that holds this package's commands alone,
// keeping stdout and stderr apart. The root prints no error and no usage
// itself, as the binary's does not.
func execute(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := &cobra.Command{Use: "reliant", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(Commands()...)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), errOut.String(), err
}
