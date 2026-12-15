package engine_approval

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// Answer answers one question as the end user the caller's session token is
// bound to, through reliant.v1's own resolution (Questions.AnswerAsEndUser),
// which admits nothing but that session token and only a question of that
// end user's run.
func (s *Service) Answer(
	ctx context.Context,
	req *connect.Request[pb.AnswerRequest],
) (*connect.Response[pb.AnswerResponse], error) {
	if _, _, err := s.admit(ctx); err != nil {
		return nil, err
	}
	if err := validate(req.Msg); err != nil {
		return nil, err
	}
	response, err := protojson.Marshal(req.Msg.GetResponse())
	if err != nil {
		return nil, svcerr.InvalidArgument("response is not a JSON object")
	}
	at, replayed, err := s.deps.Questions.AnswerAsEndUser(ctx, req.Msg.GetQuestionId(), string(response))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.AnswerResponse{
		QuestionId: req.Msg.GetQuestionId(),
		AnswerTime: timestamppb.New(at),
		Replayed:   replayed,
	}), nil
}
