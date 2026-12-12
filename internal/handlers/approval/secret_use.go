// Copyright (c) 2025 Reliant Labs
package approval

import (
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A secret-use card (an agent's run_with_secrets call) lets one exact
// command run with stored secrets in its environment. It is approved only on
// its own, never with others in a batch, and only by a person in the Reliant
// app (auth.RequireApprovalDecider; never through Reliant Engine).

// ReasonSecretUseApprovedAlone is the error reason for approving a
// secret-use card in a batch: it is approved only on its own.
const ReasonSecretUseApprovedAlone = "secret_use_approved_alone"

// secretUseToProto is the typed card of a secret use. Names only: the
// approval never holds a value.
func secretUseToProto(u *core.SecretUse) *reliantv1.SecretUse { return u.Proto() }
