// Copyright (c) 2025 Reliant Labs
package approval

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
)

// ReasonInvalidActionTaken is the error reason for deciding an approval that
// offers options with an action_taken that is not one of them, or with one
// whose direction does not match the RPC (a denying option sent with Approve,
// an allowing one with Deny).
const ReasonInvalidActionTaken = "invalid_action_taken"

// approvalCard is the part of an approval's JSON metadata that the card of a
// paused tool call shows: the options that replace plain approve/deny and the
// markdown body. The workflow writes it from toolinput.ApprovalMetadata
// (design §5.4). Only these keys are read, so nothing else the metadata holds
// reaches a client through them.
type approvalCard struct {
	Options      []approvalCardOption `json:"options"`
	BodyMarkdown string               `json:"body_markdown"`
	// Arguments is the call's full arguments when BodyMarkdown shows them
	// cut short (toolinput.ApprovalMetadata).
	Arguments string `json:"arguments"`
}

type approvalCardOption struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Denies      bool   `json:"denies"`
}

// cardOf reads a's card from its metadata. An approval with no metadata, or
// metadata that does not parse as a card, has an empty card: plain
// approve/deny, as before options existed.
func cardOf(a *db.Approval) approvalCard {
	var c approvalCard
	if a == nil || a.Metadata == nil || *a.Metadata == "" {
		return c
	}
	if err := json.Unmarshal([]byte(*a.Metadata), &c); err != nil {
		return approvalCard{}
	}
	return c
}

// fillCard sets proto's options and body from a's card.
func fillCard(proto *reliantv1.Approval, a *db.Approval) {
	c := cardOf(a)
	for _, o := range c.Options {
		po := &reliantv1.ApprovalOption{Value: o.Value, Label: o.Label, Denies: o.Denies}
		if o.Description != "" {
			po.Description = &o.Description
		}
		proto.Options = append(proto.Options, po)
	}
	if c.BodyMarkdown != "" {
		body := c.BodyMarkdown
		proto.BodyMarkdown = &body
	}
	if c.Arguments != "" {
		args := c.Arguments
		proto.CallArguments = &args
	}
}

// checkActionTaken refuses deciding a with actionTaken when a offers options
// and actionTaken is not one of their values, or names an option whose denies
// flag does not match the decision (approved). With no options any value is
// kept as the clicked button, as before; with no value the decision stands on
// its own (an old client): Approve takes the first allowing option and Deny
// declines (toolinput.DecisionFor).
func checkActionTaken(a *db.Approval, approved bool, actionTaken string) error {
	if actionTaken == "" {
		return nil
	}
	opts := cardOf(a).Options
	if len(opts) == 0 {
		return nil
	}
	for _, o := range opts {
		if o.Value != actionTaken {
			continue
		}
		switch {
		case o.Denies && approved:
			return invalidActionTaken(fmt.Sprintf("%q refuses the call: send it with Deny, not Approve.", actionTaken))
		case !o.Denies && !approved:
			return invalidActionTaken(fmt.Sprintf("%q allows the call: send it with Approve, not Deny.", actionTaken))
		}
		return nil
	}
	values := make([]string, 0, len(opts))
	for _, o := range opts {
		if o.Denies == !approved {
			values = append(values, o.Value)
		}
	}
	if len(values) == 0 {
		return invalidActionTaken(fmt.Sprintf("%q is not one of this approval's options, and none of them is sent with this RPC: send no action_taken.", actionTaken))
	}
	return invalidActionTaken(fmt.Sprintf("%q is not one of this approval's options (%s).", actionTaken, strings.Join(values, ", ")))
}

func invalidActionTaken(msg string) error {
	return svcerr.WithReason(svcerr.InvalidArgument("action_taken: "+msg), ReasonInvalidActionTaken)
}
