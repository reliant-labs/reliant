// Copyright (c) 2025 Reliant Labs
package chat_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	chat "github.com/reliant-labs/reliant/internal/handlers/chat"
)

// TestAppendVoiceTranscript_Generated: AppendVoiceTranscript refuses a
// malformed request before it reads the chat. What it saves, and that it
// starts nothing, is in rpc_append_voice_transcript_test.go.
func TestAppendVoiceTranscript_Generated(t *testing.T) {
	t.Parallel()

	svc := chat.NewTestChat(t)
	person := func(text string) *pb.VoiceTranscriptTurn {
		return &pb.VoiceTranscriptTurn{ClientTurnId: uuid.NewString(), Speaker: pb.VoiceSpeaker_VOICE_SPEAKER_PERSON, Text: text}
	}
	req := func(turns ...*pb.VoiceTranscriptTurn) *connect.Request[pb.AppendVoiceTranscriptRequest] {
		return connect.NewRequest(&pb.AppendVoiceTranscriptRequest{ChatId: "chat-1", Turns: turns})
	}
	tooMany := make([]*pb.VoiceTranscriptTurn, 51)
	for i := range tooMany {
		tooMany[i] = person("hi")
	}
	repeated := person("hello")

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.AppendVoiceTranscriptRequest, pb.AppendVoiceTranscriptResponse]{
		{
			Name:    "chat_id is required",
			Req:     connect.NewRequest(&pb.AppendVoiceTranscriptRequest{Turns: []*pb.VoiceTranscriptTurn{person("hi")}}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "at least one turn",
			Req:     req(),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "at most 50 turns",
			Req:     req(tooMany...),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "client_turn_id is a UUID",
			Req:     req(&pb.VoiceTranscriptTurn{ClientTurnId: "turn-1", Speaker: pb.VoiceSpeaker_VOICE_SPEAKER_PERSON, Text: "hi"}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "client_turn_id is not repeated in one call",
			Req:     req(repeated, repeated),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "text is required",
			Req:     req(person("   ")),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "text is at most 8000 characters",
			Req:     req(person(strings.Repeat("é", 8001))),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "speaker is required",
			Req:     req(&pb.VoiceTranscriptTurn{ClientTurnId: uuid.NewString(), Text: "hi"}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			Name:    "cut is for agent turns only",
			Req:     req(&pb.VoiceTranscriptTurn{ClientTurnId: uuid.NewString(), Speaker: pb.VoiceSpeaker_VOICE_SPEAKER_PERSON, Text: "hi", Cut: true}),
			Ctx:     chat.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
	}, svc.AppendVoiceTranscript)
}
