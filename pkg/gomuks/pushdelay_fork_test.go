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

import (
	"encoding/json"
	"testing"
	"time"

	"maunium.net/go/mautrix/id"
)

const testHoldDelay = 50 * time.Millisecond

func newTestHoldQueue() (*pushHoldQueue, chan []heldPush) {
	sent := make(chan []heldPush, 10)
	return &pushHoldQueue{delay: testHoldDelay, send: func(due []heldPush) { sent <- due }}, sent
}

func testMsgs(rooms ...id.RoomID) ([]json.RawMessage, []*PushNewMessage) {
	raws := make([]json.RawMessage, len(rooms))
	msgs := make([]*PushNewMessage, len(rooms))
	for i, room := range rooms {
		raws[i] = json.RawMessage(`{}`)
		msgs[i] = &PushNewMessage{RoomID: room}
	}
	return raws, msgs
}

func roomsOf(due []heldPush) []id.RoomID {
	rooms := make([]id.RoomID, len(due))
	for i, hp := range due {
		rooms[i] = hp.msg.RoomID
	}
	return rooms
}

func expectSent(t *testing.T, sent chan []heldPush) []heldPush {
	t.Helper()
	select {
	case due := <-sent:
		return due
	case <-time.After(testHoldDelay * 10):
		t.Fatal("held pushes were never sent")
		return nil
	}
}

func expectNothingSent(t *testing.T, sent chan []heldPush) {
	t.Helper()
	select {
	case due := <-sent:
		t.Fatalf("unexpected push for %v", roomsOf(due))
	case <-time.After(testHoldDelay * 3):
	}
}

func TestPushHold_SentAfterDelay(t *testing.T) {
	q, sent := newTestHoldQueue()
	start := time.Now()
	q.hold(testMsgs("!a", "!b"))
	due := expectSent(t, sent)
	if elapsed := time.Since(start); elapsed < testHoldDelay {
		t.Errorf("sent after %v, before the %v delay", elapsed, testHoldDelay)
	}
	if got := roomsOf(due); len(got) != 2 || got[0] != "!a" || got[1] != "!b" {
		t.Errorf("sent %v, want [!a !b]", got)
	}
}

func TestPushHold_DismissalCancelsRoom(t *testing.T) {
	q, sent := newTestHoldQueue()
	q.hold(testMsgs("!a", "!b", "!a"))
	if n := q.cancelRoom("!a"); n != 2 {
		t.Errorf("cancelled %d, want 2", n)
	}
	due := expectSent(t, sent)
	if got := roomsOf(due); len(got) != 1 || got[0] != "!b" {
		t.Errorf("sent %v, want [!b]", got)
	}
}

func TestPushHold_AllCancelledSendsNothing(t *testing.T) {
	q, sent := newTestHoldQueue()
	q.hold(testMsgs("!a"))
	q.cancelRoom("!a")
	expectNothingSent(t, sent)
}

func TestPushHold_LaterMessageKeepsItsOwnDelay(t *testing.T) {
	q, sent := newTestHoldQueue()
	q.hold(testMsgs("!a"))
	time.Sleep(testHoldDelay * 3 / 4)
	q.hold(testMsgs("!b"))
	first := expectSent(t, sent)
	if got := roomsOf(first); len(got) != 1 || got[0] != "!a" {
		t.Fatalf("first batch %v, want [!a]", got)
	}
	// !b was queued later, so it can still be cancelled after !a went out.
	if n := q.cancelRoom("!b"); n != 1 {
		t.Errorf("cancelled %d, want 1", n)
	}
	expectNothingSent(t, sent)
}

func TestPushHold_CallsNotHeld(t *testing.T) {
	q, sent := newTestHoldQueue()
	forkPushQueueOnce.Do(func() {})
	orig := forkPushQueue
	forkPushQueue = q
	t.Cleanup(func() { forkPushQueue = orig })
	resetMessagePushed(t)

	raws, msgs := testMsgs("!call", "!text")
	msgs[0].RTC = &PushRTCNotification{}
	push := &PushNotification{RawMessages: raws, OrigMessages: msgs}
	(&Gomuks{}).holdForkMessagePushes(push)
	if len(push.OrigMessages) != 1 || push.OrigMessages[0].RoomID != "!call" {
		t.Fatalf("left %v to send now, want only the call", push.OrigMessages)
	}
	if !shouldPushDismiss("!call") {
		t.Error("call sent now should allow its dismissal")
	}
	// The held message is not pushed yet, so a dismissal (after the room's first) is skipped.
	shouldPushDismiss("!text")
	if shouldPushDismiss("!text") {
		t.Error("held message should not allow a dismissal before it is sent")
	}
	if got := roomsOf(expectSent(t, sent)); len(got) != 1 || got[0] != "!text" {
		t.Errorf("held %v, want [!text]", got)
	}
}
