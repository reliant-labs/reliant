// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// Bounds on one AppendVoiceTranscript call.
const (
	maxVoiceTranscriptTurns    = 50
	maxVoiceTranscriptTurnText = 8000
)

// voiceTranscriptCutMark ends an agent turn the person cut off, so the saved
// text reads as interrupted after the call, and to the voice agent that
// reads it back when the call is resumed.
const voiceTranscriptCutMark = " —"

// AppendVoiceTranscript saves a voice call's spoken turns into the chat's
// root thread as DISPLAY_STYLE_TRANSCRIPT messages.
//
// It is a write and nothing else for the chat's agent: no run is started,
// resumed or woken, and nothing is queued in a mailbox, so the agent never
// answers these turns. (A phone chat still to be named is named by them:
// titlePhoneChat.) Prompt assembly skips TRANSCRIPT rows (core.Message.TranscriptOnly),
// which is also why one may land between a tool call and its result while
// the chat's run is mid-turn. Each saved row publishes the usual chat update
// (messagewrite), so an open chat view shows the turns as they are said.
//
// The chat's agent is not kept in the dark: the next message that starts or
// continues its run carries what was said since its last turn, once
// (internal/spokencontext). Until then the turns wait; hanging up is not a
// message.
//
// A turn is saved once: its client_turn_id is the row's id, so a repeat (a
// flush retried after a lost response) answers with the row already there.
func (s *Service) AppendVoiceTranscript(
	ctx context.Context,
	req *connect.Request[pb.AppendVoiceTranscriptRequest],
) (*connect.Response[pb.AppendVoiceTranscriptResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.GetChatId() == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}
	turns, err := parseVoiceTranscriptTurns(req.Msg.GetTurns())
	if err != nil {
		return nil, err
	}

	chat, err := s.getChatForUser(ctx, req.Msg.GetChatId(), userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	thread := chat.MainThreadID()
	if thread == "" {
		return nil, svcerr.FailedPrecondition("the chat has not started: start it before writing its transcript")
	}

	ids := make([]string, 0, len(turns))
	personSpoke := false
	for _, turn := range turns {
		id, err := s.saveVoiceTranscriptTurn(ctx, chat.ID, thread, turn)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
		personSpoke = personSpoke || turn.role == pb.MessageRole_MESSAGE_ROLE_USER
	}
	if personSpoke {
		s.titlePhoneChat(ctx, chat)
	}
	return connect.NewResponse(&pb.AppendVoiceTranscriptResponse{MessageIds: ids}), nil
}

// voiceTranscriptTurn is one validated turn, ready to save.
type voiceTranscriptTurn struct {
	id      string
	role    pb.MessageRole
	content string
}

// parseVoiceTranscriptTurns validates a request's turns and returns them in
// spoken order with their stored role and text.
func parseVoiceTranscriptTurns(turns []*pb.VoiceTranscriptTurn) ([]voiceTranscriptTurn, error) {
	if len(turns) == 0 {
		return nil, svcerr.InvalidArgument("at least one turn is required")
	}
	if len(turns) > maxVoiceTranscriptTurns {
		return nil, svcerr.InvalidArgument(fmt.Sprintf("at most %d turns per call", maxVoiceTranscriptTurns))
	}
	out := make([]voiceTranscriptTurn, 0, len(turns))
	seen := make(map[string]bool, len(turns))
	for i, turn := range turns {
		id, err := uuid.Parse(turn.GetClientTurnId())
		if err != nil {
			return nil, svcerr.InvalidArgument(fmt.Sprintf("turns[%d].client_turn_id must be a UUID", i))
		}
		if seen[id.String()] {
			return nil, svcerr.InvalidArgument(fmt.Sprintf("turns[%d].client_turn_id repeats an earlier turn of this call", i))
		}
		seen[id.String()] = true

		text := strings.TrimSpace(turn.GetText())
		if text == "" {
			return nil, svcerr.InvalidArgument(fmt.Sprintf("turns[%d].text is required", i))
		}
		if utf8.RuneCountInString(text) > maxVoiceTranscriptTurnText {
			return nil, svcerr.InvalidArgument(fmt.Sprintf("turns[%d].text is longer than %d characters", i, maxVoiceTranscriptTurnText))
		}

		var role pb.MessageRole
		switch turn.GetSpeaker() {
		case pb.VoiceSpeaker_VOICE_SPEAKER_PERSON:
			if turn.GetCut() {
				return nil, svcerr.InvalidArgument(fmt.Sprintf("turns[%d].cut is for agent turns only", i))
			}
			role = pb.MessageRole_MESSAGE_ROLE_USER
		case pb.VoiceSpeaker_VOICE_SPEAKER_AGENT:
			role = pb.MessageRole_MESSAGE_ROLE_ASSISTANT
			if turn.GetCut() {
				text += voiceTranscriptCutMark
			}
		default:
			return nil, svcerr.InvalidArgument(fmt.Sprintf("turns[%d].speaker is required", i))
		}
		out = append(out, voiceTranscriptTurn{id: id.String(), role: role, content: text})
	}
	return out, nil
}

// saveVoiceTranscriptTurn saves one turn under its client id, or returns the
// id of the row an earlier attempt saved. An id that names any other message
// (another chat's, or one this chat did not get from a transcript write) is
// refused, with one answer for both so it discloses nothing about the other.
func (s *Service) saveVoiceTranscriptTurn(ctx context.Context, chatID, thread string, turn voiceTranscriptTurn) (string, error) {
	if id, err := s.savedVoiceTranscriptTurn(ctx, chatID, turn.id); err != nil || id != "" {
		return id, err
	}
	style := int32(pb.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT)
	workflowID := thread
	msg, created, err := s.deps.Writer.SaveMessageToThreadOnce(ctx, chatID, thread, int32(turn.role), turn.content, &workflowID, nil, &style, turn.id)
	if err != nil {
		return "", svcerr.WrapOr(err, svcerr.Internal("failed to save the transcript"))
	}
	if !created {
		// A repeat of this turn racing this one saved it first.
		return s.savedVoiceTranscriptTurn(ctx, chatID, turn.id)
	}
	return msg.ID, nil
}

// errVoiceTurnReused answers a client_turn_id that names a message other than
// this chat's transcript turn.
var errVoiceTurnReused = svcerr.AlreadyExists("client_turn_id was already used for a different message; use a new id for each turn")

// savedVoiceTranscriptTurn is the id of the transcript row saved under id in
// chatID, or "" when there is none.
func (s *Service) savedVoiceTranscriptTurn(ctx context.Context, chatID, id string) (string, error) {
	msg, err := s.deps.Messages.FindMessage(ctx, id)
	if err != nil {
		return "", svcerr.WrapOr(err, svcerr.Internal("failed to check for an earlier transcript write"))
	}
	if msg == nil {
		return "", nil
	}
	if msg.ChatID != chatID || !msg.TranscriptOnly() {
		return "", errVoiceTurnReused
	}
	return msg.ID, nil
}
