// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"strings"

	"github.com/reliant-labs/reliant/internal/machinepool"
)

// LabelsFlag is a repeatable key=value flag (`--label pool=pipeline --label
// gate=yes`, or `--label pool=pipeline,gate=yes`). Each use is checked as it
// is parsed, so a bad label is refused before the command runs.
type LabelsFlag struct {
	// Name is the flag's name, for its errors.
	Name string
	args []string
}

func (f *LabelsFlag) Set(s string) error {
	if _, err := machinepool.ParseLabels([]string{s}, "--"+f.Name); err != nil {
		return err
	}
	f.args = append(f.args, s)
	return nil
}

func (f *LabelsFlag) String() string { return strings.Join(f.args, ",") }

func (f *LabelsFlag) Type() string { return "key=value" }

// Labels is every use of the flag as one label map (a key given twice takes
// its last value); nil when it was not used.
func (f *LabelsFlag) Labels() (map[string]string, error) {
	return machinepool.ParseLabels(f.args, "--"+f.Name)
}
