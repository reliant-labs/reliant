// Copyright (c) 2025 Reliant Labs

// Package askuser is the app's name for the ask_user question metadata parser.
// The implementation lives in the SDK (sdk/go/reliant/askuser), which the follow
// engine needs and which cannot import this module; every name here is an alias
// of it, so there is one parser and the web client's askUserUtils.ts has one Go
// counterpart to agree with. PickedOptions is this module's own: what an answer
// to a question that waits for nobody says.
//
//forge:exclude-contract: aliases of sdk/go/reliant/askuser and one pure function
package askuser

import sdk "github.com/reliant-labs/reliant/sdk/go/reliant/askuser"

type (
	Option   = sdk.Option
	Question = sdk.Question
	Metadata = sdk.Metadata
	Answer   = sdk.Answer
)

const (
	TaskDone    = sdk.TaskDone
	TaskNotDone = sdk.TaskNotDone
)

var (
	ParseMetadata     = sdk.ParseMetadata
	TaskAnswer        = sdk.TaskAnswer
	IsAskUser         = sdk.IsAskUser
	BuildResponseData = sdk.BuildResponseData
)
