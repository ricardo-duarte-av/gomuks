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

//go:build !js

package gomuks

// Message pushes held back for a few seconds, which only this fork does. With another client open,
// a message is often read seconds after it arrives, so the device got a push showing it and, right
// after, a high-priority push dismissing it: two wake-ups for nothing. Holding message pushes for
// pushHoldDelay lets a dismissal that comes in meanwhile cancel them, and since the dismissal is
// only pushed for rooms that had a message pushed (pushdismiss_fork.go), it is not pushed either.
// Dismissals themselves, invites, calls and the desktop channel are not delayed.

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/util/ptr"
	"maunium.net/go/mautrix/id"
)

// pushHoldDelay is how long a message push waits for a dismissal that would cancel it.
const pushHoldDelay = 5 * time.Second

type heldPush struct {
	raw    json.RawMessage
	msg    *PushNewMessage
	sendAt time.Time
}

// pushHoldQueue holds message pushes until they're due, then passes them to send in one batch.
type pushHoldQueue struct {
	delay time.Duration
	lock  sync.Mutex
	held  []heldPush
	timer *time.Timer
	send  func([]heldPush)
}

// hold queues messages to be sent after the delay.
func (q *pushHoldQueue) hold(raws []json.RawMessage, msgs []*PushNewMessage) {
	q.lock.Lock()
	defer q.lock.Unlock()
	sendAt := time.Now().Add(q.delay)
	for i, raw := range raws {
		q.held = append(q.held, heldPush{raw: raw, msg: msgs[i], sendAt: sendAt})
	}
	if q.timer == nil && len(q.held) > 0 {
		q.timer = time.AfterFunc(q.delay, q.flush)
	}
}

// cancelRoom drops the held pushes of a room and returns how many there were.
func (q *pushHoldQueue) cancelRoom(roomID id.RoomID) int {
	q.lock.Lock()
	defer q.lock.Unlock()
	kept := q.held[:0]
	for _, hp := range q.held {
		if hp.msg.RoomID != roomID {
			kept = append(kept, hp)
		}
	}
	cancelled := len(q.held) - len(kept)
	clear(q.held[len(kept):])
	q.held = kept
	return cancelled
}

// flush sends the pushes that are due and schedules the next flush, if anything is left.
func (q *pushHoldQueue) flush() {
	q.lock.Lock()
	// Pushes due within a tenth of the delay go out together, instead of as separate pushes.
	cutoff := time.Now().Add(q.delay / 10)
	n := 0
	for n < len(q.held) && !q.held[n].sendAt.After(cutoff) {
		n++
	}
	due := make([]heldPush, n)
	copy(due, q.held)
	q.held = append(q.held[:0], q.held[n:]...)
	if len(q.held) > 0 {
		q.timer = time.AfterFunc(time.Until(q.held[0].sendAt), q.flush)
	} else {
		q.timer = nil
	}
	q.lock.Unlock()
	if len(due) > 0 {
		q.send(due)
	}
}

var (
	forkPushQueue     *pushHoldQueue
	forkPushQueueOnce sync.Once
)

func (gmx *Gomuks) pushQueue() *pushHoldQueue {
	forkPushQueueOnce.Do(func() {
		forkPushQueue = &pushHoldQueue{delay: pushHoldDelay, send: gmx.sendHeldPushes}
	})
	return forkPushQueue
}

// holdForkMessagePushes queues the message pushes of push to be sent later, leaving only call
// pushes (started or ended calls that don't ring) in push to be sent now, as a call shown a few
// seconds late is worse than an extra push. Ringing calls never reach this: upstream sends them
// as pushes of their own.
func (gmx *Gomuks) holdForkMessagePushes(push *PushNotification) {
	var heldRaws, nowRaws []json.RawMessage
	var heldMsgs, nowMsgs []*PushNewMessage
	for i, msg := range push.OrigMessages {
		if msg.Call != nil {
			nowRaws = append(nowRaws, push.RawMessages[i])
			nowMsgs = append(nowMsgs, msg)
			markMessagePushed(msg.RoomID)
		} else {
			heldRaws = append(heldRaws, push.RawMessages[i])
			heldMsgs = append(heldMsgs, msg)
		}
	}
	push.RawMessages, push.OrigMessages = nowRaws, nowMsgs
	gmx.pushQueue().hold(heldRaws, heldMsgs)
}

// cancelForkHeldPushes drops the held message pushes of a room whose notifications were dismissed.
// A dismissal only happens once the room has no unread notifications left, so all of them were read.
func (gmx *Gomuks) cancelForkHeldPushes(roomID id.RoomID) {
	if n := gmx.pushQueue().cancelRoom(roomID); n > 0 {
		gmx.Log.Debug().
			Stringer("room_id", roomID).
			Int("count", n).
			Msg("Dropped held message pushes, as the room was read")
	}
}

func (gmx *Gomuks) sendHeldPushes(due []heldPush) {
	ctx := gmx.Log.With().
		Str("action", "send held push notification").
		Logger().WithContext(context.Background())
	// Syncs are handled concurrently, so a dismissal could have been seen before the push it
	// should have cancelled was held. Check the room is still unread before sending.
	unread := make(map[id.RoomID]bool)
	var push PushNotification
	for _, hp := range due {
		roomID := hp.msg.RoomID
		isUnread, checked := unread[roomID]
		if !checked {
			room, err := gmx.Client.DB.Room.Get(ctx, roomID)
			if err != nil {
				zerolog.Ctx(ctx).Err(err).Stringer("room_id", roomID).Msg("Failed to get room for held push")
			}
			// Send if the room can't be checked, rather than lose a notification.
			isUnread = err != nil || room == nil || room.UnreadNotifications > 0
			unread[roomID] = isUnread
		}
		if !isUnread {
			continue
		}
		push.RawMessages = append(push.RawMessages, hp.raw)
		push.OrigMessages = append(push.OrigMessages, hp.msg)
		markMessagePushed(roomID)
	}
	if len(push.RawMessages) == 0 {
		return
	}
	pushRegs, err := gmx.Client.DB.PushRegistration.GetAll(ctx)
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to get push registrations")
		return
	}
	push.Timestamp = jsontime.UnixMilliNow()
	exp := time.Now().Add(24 * time.Hour)
	push.ImageAuth = gmx.generateImageToken(24 * time.Hour)
	push.ImageAuthExpiry = ptr.Ptr(jsontime.UM(exp))
	gmx.splitAndSendPush(ctx, pushRegs, &push, nil)
}
