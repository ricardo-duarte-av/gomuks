// Copyright (c) 2026 Tulir Asokan
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package jsoncmd

import (
	"encoding/json"

	"go.mau.fi/util/jsontime"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Fork-only commands for scheduled messages (MSC4140 delayed events). They live in their own
// files so that merging upstream stays conflict-free: the only upstream line touched is the
// fallback hook in handleJSONCommand's default branch.
const (
	ReqSendDelayedMessage       Name = "send_delayed_message"
	ReqGetDelayedEvents         Name = "get_delayed_events"
	ReqRescheduleDelayedMessage Name = "reschedule_delayed_message"
)

// ForkNames lists the fork-only commands, for clients that want to feature-detect them.
var ForkNames = []Name{
	ReqSendDelayedMessage,
	ReqGetDelayedEvents,
	ReqRescheduleDelayedMessage,
}

var (
	// SendDelayedMessage schedules a message like send_message would build it (markdown, mentions,
	// replies, threads, media base_content), encrypted when the room is, to be sent by the
	// homeserver after delay_ms. No local echo is created; the event shows up through sync once
	// the homeserver sends it.
	SendDelayedMessage = &CommandSpec[*SendDelayedMessageParams, *DelayedEventRef]{Name: ReqSendDelayedMessage}
	// GetDelayedEvents lists the account's scheduled delayed events, with encrypted content
	// decrypted when the Megolm session is known.
	GetDelayedEvents = &CommandSpec[*GetDelayedEventsParams, *DelayedEventsResponse]{Name: ReqGetDelayedEvents}
	// RescheduleDelayedMessage moves a scheduled message to a new delay: it schedules the same
	// content again and cancels the old one.
	RescheduleDelayedMessage = &CommandSpec[*RescheduleDelayedMessageParams, *DelayedEventRef]{Name: ReqRescheduleDelayedMessage}
)

type SendDelayedMessageParams struct {
	SendMessageParams
	Delay jsontime.Milliseconds `json:"delay_ms"`
}

type GetDelayedEventsParams struct {
	NextBatch string `json:"next_batch,omitempty"`
}

type RescheduleDelayedMessageParams struct {
	DelayID id.DelayID            `json:"delay_id"`
	Delay   jsontime.Milliseconds `json:"delay_ms"`
}

type DelayedEventRef struct {
	DelayID id.DelayID `json:"delay_id"`
	// SendTS is when the homeserver is expected to send the event (local clock, unix ms).
	SendTS jsontime.UnixMilli `json:"send_ts"`
}

type DelayedEvent struct {
	DelayID      id.DelayID         `json:"delay_id"`
	RoomID       id.RoomID          `json:"room_id"`
	Type         event.Type         `json:"type"`
	StateKey     *string            `json:"state_key,omitempty"`
	Delay        int64              `json:"delay"`
	RunningSince jsontime.UnixMilli `json:"running_since"`
	SendTS       jsontime.UnixMilli `json:"send_ts"`
	Content      json.RawMessage    `json:"content"`
	// Set when Type is m.room.encrypted and the Megolm session is known.
	DecryptedType string          `json:"decrypted_type,omitempty"`
	Decrypted     json.RawMessage `json:"decrypted,omitempty"`
}

type DelayedEventsResponse struct {
	Scheduled []*DelayedEvent `json:"scheduled"`
	NextBatch string          `json:"next_batch,omitempty"`
}
