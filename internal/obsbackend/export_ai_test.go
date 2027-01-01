package obsbackend

import "context"

// LocalAIScores runs the scores read over a local ClickStack that has been
// given a scores table (the hosted tenant's; a real local ClickStack has
// none, so Local is no AIScoresReader): what proves the statement on a real
// ClickHouse.
func LocalAIScores(ctx context.Context, l Local, req AIScoresRequest) (AIScoresResult, error) {
	return aiScores(ctx, req, l.Query)
}
