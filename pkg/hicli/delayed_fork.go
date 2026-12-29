// Copyright (c) 2026 Tulir Asokan
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package hicli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/util/jsontime"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/format"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
)

// Scheduled messages (MSC4140 delayed events), fork-only. Everything lives here and in
// jsoncmd/delayed_fork.go; upstream code is only touched by the one-line fallback in
// handleJSONCommand's default branch.

func (h *HiClient) handleForkJSONCommand(ctx context.Context, req *JSONCommand) (any, bool, error) {
	var resp any
	var err error
	switch req.Command {
	case jsoncmd.ReqSendDelayedMessage:
		resp, err = jsoncmd.SendDelayedMessage.RunCtx(ctx, req.Data, h.SendDelayedMessage)
	case jsoncmd.ReqGetDelayedEvents:
		resp, err = jsoncmd.GetDelayedEvents.RunCtx(ctx, req.Data, h.GetDelayedEvents)
	case jsoncmd.ReqRescheduleDelayedMessage:
		resp, err = jsoncmd.RescheduleDelayedMessage.RunCtx(ctx, req.Data, h.RescheduleDelayedMessage)
	default:
		return nil, false, nil
	}
	return resp, true, err
}

var errScheduledCommand = errors.New("commands can't be scheduled")

// buildDelayedMessage mirrors what SendMessage builds, minus the slash commands that only make
// sense when sending now (/timestamp, /unencrypted, bot commands...).
func (h *HiClient) buildDelayedMessage(ctx context.Context, params *jsoncmd.SendMessageParams) (event.Type, *event.Content, error) {
	text := params.Text
	msgType := event.MsgText
	rawInputBody := false
	var perMessageProfile *event.BeeperPerMessageProfile
	globalPMPs := h.getPerMessageProfiles(ctx)
	roomPMPs := h.getPerMessageProfilesForRoom(ctx, params.RoomID)
Loop:
	for {
		if perMessageProfile == nil {
			text, perMessageProfile = event.PickPerMessageProfile(globalPMPs, roomPMPs, text)
		}
		spaceIdx := strings.IndexByte(text, ' ')
		if spaceIdx < 2 {
			break
		}
		switch strings.ToLower(text[:spaceIdx]) {
		case "/rawinputbody":
			rawInputBody = true
		case "/me":
			msgType = event.MsgEmote
		case "/notice":
			msgType = event.MsgNotice
		default:
			break Loop
		}
		text = text[spaceIdx+1:]
	}
	var content event.MessageEventContent
	if text != "" {
		if strings.HasPrefix(text, "//") {
			text = text[1:]
		} else if strings.HasPrefix(text, "/") && msgType == event.MsgText && !rawInputBody {
			return event.Type{}, nil, errScheduledCommand
		}
		content = format.RenderMarkdownCustom(text, defaultNoHTML)
		if rawInputBody {
			content.Body = text
		}
	}
	content.MsgType = msgType
	if base := params.BaseContent; base != nil {
		if base.MSC4391BotCommand != nil {
			return event.Type{}, nil, errScheduledCommand
		}
		if text != "" {
			base.Body = content.Body
			base.Format = content.Format
			base.FormattedBody = content.FormattedBody
			base.Mentions = content.Mentions
		}
		content = *base
		if text == "" && content.MsgType.IsText() && content.FormattedBody != "" && content.Body == "" {
			content.Body, _ = format.HTMLToMarkdownFull(htmlToMarkdownForInput, content.FormattedBody)
		}
	}
	if perMessageProfile != nil {
		content.BeeperPerMessageProfile = perMessageProfile
		content.AddPerMessageProfileFallback()
	}
	if content.Mentions == nil {
		content.Mentions = &event.Mentions{}
	}
	if params.Mentions != nil {
		content.Mentions.Room = params.Mentions.Room
		for _, userID := range params.Mentions.UserIDs {
			if userID != h.Account.UserID {
				content.Mentions.Add(userID)
			}
		}
	}
	content.BeeperLinkPreviews = params.URLPreviews
	if params.RelatesTo != nil {
		if params.RelatesTo.Type == event.RelReplace {
			return event.Type{}, nil, errors.New("edits can't be scheduled")
		}
		content.RelatesTo = params.RelatesTo
	}
	evtType := event.EventMessage
	if content.MsgType == "m.sticker" {
		content.MsgType = ""
		evtType = event.EventSticker
	}
	return evtType, &event.Content{Parsed: content, Raw: params.Extra}, nil
}

// sendDelayed encrypts the content if the room is encrypted and asks the homeserver to send it
// after delay.
func (h *HiClient) sendDelayed(
	ctx context.Context, roomID id.RoomID, evtType event.Type, content any, delay time.Duration,
) (*jsoncmd.DelayedEventRef, error) {
	if delay <= 0 {
		return nil, errors.New("delay_ms must be positive")
	}
	room, err := h.DB.Room.Get(ctx, roomID)
	if err != nil {
		return nil, fmt.Errorf("failed to get room metadata: %w", err)
	} else if room == nil {
		return nil, fmt.Errorf("unknown room")
	}
	raw, err := json.Marshal(content)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal event content: %w", err)
	}
	sendType := evtType
	sendContent := json.RawMessage(raw)
	if room.EncryptionEvent != nil && evtType != event.EventEncrypted && evtType != event.EventReaction {
		encrypted, err := h.Encrypt(ctx, room, evtType, json.RawMessage(raw))
		if err != nil {
			return nil, fmt.Errorf("failed to encrypt: %w", err)
		}
		sendType = event.EventEncrypted
		if sendContent, err = json.Marshal(encrypted); err != nil {
			return nil, fmt.Errorf("failed to marshal encrypted content: %w", err)
		}
	}
	resp, err := h.Client.SendMessageEvent(ctx, room.ID, sendType, sendContent, mautrix.ReqSendEvent{
		UnstableDelay: delay,
		DontEncrypt:   true,
	})
	if err != nil {
		return nil, err
	} else if resp.UnstableDelayID == "" {
		return nil, errors.New("homeserver sent the event right away instead of scheduling it (MSC4140 unsupported?)")
	}
	return &jsoncmd.DelayedEventRef{
		DelayID: resp.UnstableDelayID,
		SendTS:  jsontime.UM(time.Now().Add(delay)),
	}, nil
}

func (h *HiClient) SendDelayedMessage(ctx context.Context, params *jsoncmd.SendDelayedMessageParams) (*jsoncmd.DelayedEventRef, error) {
	evtType, content, err := h.buildDelayedMessage(ctx, &params.SendMessageParams)
	if err != nil {
		return nil, err
	}
	return h.sendDelayed(ctx, params.RoomID, evtType, content, params.Delay.Duration)
}

// decryptOwnDelayed reads an encrypted scheduled event with the inbound copy of our own Megolm
// session. It deliberately bypasses OlmMachine.DecryptMegolmEvent: that records the message index
// against an event ID for replay protection, and the real event (with its real ID) would then be
// rejected as a replay once the homeserver sends it.
func (h *HiClient) decryptOwnDelayed(ctx context.Context, roomID id.RoomID, raw json.RawMessage) (string, json.RawMessage, error) {
	var encrypted event.EncryptedEventContent
	if err := json.Unmarshal(raw, &encrypted); err != nil {
		return "", nil, err
	} else if encrypted.Algorithm != id.AlgorithmMegolmV1 {
		return "", nil, fmt.Errorf("unsupported algorithm %s", encrypted.Algorithm)
	}
	sess, err := h.CryptoStore.GetGroupSession(ctx, roomID, encrypted.SessionID)
	if err != nil {
		return "", nil, err
	} else if sess == nil {
		return "", nil, fmt.Errorf("unknown session %s", encrypted.SessionID)
	}
	plaintext, _, err := sess.Internal.Decrypt(encrypted.MegolmCiphertext)
	if err != nil {
		return "", nil, err
	}
	var payload struct {
		RoomID  id.RoomID       `json:"room_id"`
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if err = json.Unmarshal(plaintext, &payload); err != nil {
		return "", nil, err
	} else if payload.RoomID != roomID {
		return "", nil, errors.New("room ID mismatch")
	}
	return payload.Type, payload.Content, nil
}

func (h *HiClient) GetDelayedEvents(ctx context.Context, params *jsoncmd.GetDelayedEventsParams) (*jsoncmd.DelayedEventsResponse, error) {
	resp, err := h.Client.DelayedEvents(ctx, &mautrix.ReqDelayedEvents{
		Status:    event.DelayStatusScheduled,
		NextBatch: params.NextBatch,
	})
	if err != nil {
		return nil, err
	}
	out := &jsoncmd.DelayedEventsResponse{Scheduled: make([]*jsoncmd.DelayedEvent, 0, len(resp.Scheduled)), NextBatch: resp.NextBatch}
	for _, evt := range resp.Scheduled {
		item := &jsoncmd.DelayedEvent{
			DelayID:      evt.DelayID,
			RoomID:       evt.RoomID,
			Type:         evt.Type,
			StateKey:     evt.StateKey,
			Delay:        evt.Delay,
			RunningSince: evt.RunningSince,
			SendTS:       jsontime.UMInt(evt.RunningSince.UnixMilli() + evt.Delay),
			Content:      evt.Content.VeryRaw,
		}
		if evt.Type == event.EventEncrypted {
			item.DecryptedType, item.Decrypted, err = h.decryptOwnDelayed(ctx, evt.RoomID, evt.Content.VeryRaw)
			if err != nil {
				log := h.Log.Debug().Err(err).Str("delay_id", string(evt.DelayID))
				log.Msg("Failed to decrypt scheduled event")
			}
		}
		out.Scheduled = append(out.Scheduled, item)
	}
	return out, nil
}

// RescheduleDelayedMessage schedules the same (already encrypted, if it was) content with the new
// delay, then cancels the old one. Order matters: if the cancel fails, the new copy is cancelled
// again so that at most one copy stays scheduled.
func (h *HiClient) RescheduleDelayedMessage(ctx context.Context, params *jsoncmd.RescheduleDelayedMessageParams) (*jsoncmd.DelayedEventRef, error) {
	existing, err := h.Client.DelayedEvents(ctx, &mautrix.ReqDelayedEvents{
		DelayID: params.DelayID,
		Status:  event.DelayStatusScheduled,
	})
	if err != nil {
		return nil, err
	}
	var old *event.ScheduledDelayedEvent
	for _, evt := range existing.Scheduled {
		if evt.DelayID == params.DelayID {
			old = evt
			break
		}
	}
	if old == nil {
		return nil, errors.New("scheduled message not found (already sent or cancelled?)")
	} else if old.StateKey != nil {
		return nil, errors.New("only messages can be rescheduled")
	}
	ref, err := h.sendDelayed(ctx, old.RoomID, old.Type, json.RawMessage(old.Content.VeryRaw), params.Delay.Duration)
	if err != nil {
		return nil, err
	}
	_, err = h.Client.UpdateDelayedEvent(ctx, &mautrix.ReqUpdateDelayedEvent{
		DelayID: params.DelayID,
		Action:  event.DelayActionCancel,
	})
	if err != nil {
		_, _ = h.Client.UpdateDelayedEvent(ctx, &mautrix.ReqUpdateDelayedEvent{
			DelayID: ref.DelayID,
			Action:  event.DelayActionCancel,
		})
		return nil, fmt.Errorf("failed to cancel the old schedule: %w", err)
	}
	return ref, nil
}
