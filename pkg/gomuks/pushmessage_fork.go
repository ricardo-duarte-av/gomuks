// gomuks - A Matrix client written in Go.
// Copyright (C) 2025 Tulir Asokan
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package gomuks

// Push notification formatting that only exists in this fork. It's kept out of pushmessage.go
// so that upstream changes to that file merge cleanly: pushmessage.go only has a single call to
// formatForkPushNotification.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/gomuks/pkg/hicli/database"
	"go.mau.fi/gomuks/pkg/hicli/jsoncmd"
)

// isImportant returns whether the notification should be delivered at high priority.
//
// Every message is: each one becomes a visible notification on the device (FCM's condition for
// high priority), and the client may alert for more than the push rules' sound tweak (an @room
// whose rule only notifies, a DM). At normal priority, Doze holds such a push until the device
// wakes, so the notification (and its sound) arrives late.
func (pnm *PushNewMessage) isImportant() bool {
	return true
}

// formatForkPushNotification formats pushes for event types that upstream doesn't notify for.
// handled is false for event types that should go through the upstream formatting.
func (gmx *Gomuks) formatForkPushNotification(
	ctx context.Context, notif *jsoncmd.SyncNotification, evtType event.Type, rawContent json.RawMessage,
) (msg *PushNewMessage, handled bool) {
	switch evtType {
	case event.EventReaction:
		text := gmx.formatReactionNotificationText(ctx, notif, rawContent)
		if text == "" {
			return nil, true
		}
		return gmx.newForkPushMessage(ctx, notif, text, false), true
	default:
		return nil, false
	}
}

// newForkPushMessage builds a push with the given text by running a plain text event through
// the upstream formatting, so that fork notifications get every field upstream fills (room info,
// sender, DM flag, etc) without duplicating that code here.
func (gmx *Gomuks) newForkPushMessage(
	ctx context.Context, notif *jsoncmd.SyncNotification, text string, mention bool,
) *PushNewMessage {
	content, err := json.Marshal(&event.MessageEventContent{MsgType: event.MsgText, Body: text})
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to marshal stand-in content for push notification")
		return nil
	}
	evt := *notif.Event
	evt.Type = event.EventMessage.Type
	evt.StateKey = nil
	evt.Content = content
	evt.Decrypted = nil
	evt.DecryptedType = ""
	evt.LocalContent = &database.LocalContent{PreviewText: text}
	standIn := *notif
	standIn.Event = &evt
	msg := gmx.formatPushNotificationMessage(ctx, &standIn)
	if msg != nil {
		msg.Mention = mention
	}
	return msg
}

// reactionTargetPreviewLength is the maximum length of the reacted-to message quoted in a reaction notification.
const reactionTargetPreviewLength = 80

func reactionKeyForNotification(key string) string {
	// Custom emoji reactions use an mxc:// URI as the key, which isn't worth showing as-is.
	if strings.HasPrefix(key, "mxc://") {
		return "with a custom emoji"
	}
	if utf8.RuneCountInString(key) > 16 {
		return string([]rune(key)[:16]) + "…"
	}
	return key
}

func (gmx *Gomuks) formatReactionNotificationText(ctx context.Context, notif *jsoncmd.SyncNotification, rawContent json.RawMessage) string {
	var content event.ReactionEventContent
	err := json.Unmarshal(rawContent, &content)
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).
			Stringer("event_id", notif.Event.ID).
			Msg("Failed to unmarshal reaction content to format push notification")
		return ""
	}
	if content.RelatesTo.Key == "" || content.RelatesTo.EventID == "" {
		return ""
	}
	key := reactionKeyForNotification(content.RelatesTo.Key)
	target, err := gmx.Client.DB.Event.GetByID(ctx, notif.Room.ID, content.RelatesTo.EventID)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).
			Stringer("event_id", content.RelatesTo.EventID).
			Msg("Failed to get reaction target for push notification")
	}
	fallback := "a message"
	if target != nil && target.Sender == gmx.Client.Account.UserID {
		fallback = "your message"
	}
	// Preview text is only generated for messages and stickers, so this doubles as an
	// event type filter. It also follows edits, so the quote matches the current text.
	var targetText string
	if target != nil {
		if localContent := target.GetLocalContent(); localContent != nil {
			targetText = localContent.PreviewText
		}
	}
	if targetText == "" {
		return fmt.Sprintf("Reacted %s to %s", key, fallback)
	}
	if utf8.RuneCountInString(targetText) > reactionTargetPreviewLength {
		targetText = string([]rune(targetText)[:reactionTargetPreviewLength]) + "…"
	}
	return fmt.Sprintf("Reacted %s to %q", key, targetText)
}
