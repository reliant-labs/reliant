// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// fakeLoginToken is the login these tests store: a fixture, not a credential.
const fakeLoginToken = "rlat_FAKE_login_fixture_not_a_credential"

// newRoot is a tree that holds this package's commands alone. It prints no
// error and no usage itself, as the binary's does not.
func newRoot() *cobra.Command {
	root := &cobra.Command{Use: "reliant", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(Commands()...)
	return root
}

// execute runs args, keeping stdout and stderr apart.
func execute(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := newRoot()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), errOut.String(), err
}

// executeIn runs args with stdin and returns everything it printed.
func executeIn(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	root := newRoot()
	var out bytes.Buffer
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}
