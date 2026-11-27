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
	"sync"
	"testing"

	"maunium.net/go/mautrix/id"
)

func resetMessagePushed(t *testing.T) {
	messagePushed = sync.Map{}
	t.Cleanup(func() { messagePushed = sync.Map{} })
}

func TestShouldPushDismiss_UnseenRoomOnce(t *testing.T) {
	resetMessagePushed(t)
	room := id.RoomID("!unseen:example.com")
	if !shouldPushDismiss(room) {
		t.Fatal("first dismissal of a room not seen since start must be pushed")
	}
	if shouldPushDismiss(room) {
		t.Fatal("second dismissal with no message pushed in between must not be pushed")
	}
}

func TestShouldPushDismiss_AfterMessagePush(t *testing.T) {
	resetMessagePushed(t)
	room := id.RoomID("!busy:example.com")
	shouldPushDismiss(room) // settle it, as if dismissed earlier
	markMessagePushed(room)
	if !shouldPushDismiss(room) {
		t.Fatal("dismissal after a message push must be pushed")
	}
	if shouldPushDismiss(room) {
		t.Fatal("repeated read receipts must not push again")
	}
	markMessagePushed(room)
	if !shouldPushDismiss(room) {
		t.Fatal("a new message push makes the next dismissal pushable again")
	}
}

func TestShouldPushDismiss_RoomsAreIndependent(t *testing.T) {
	resetMessagePushed(t)
	quiet, busy := id.RoomID("!quiet:example.com"), id.RoomID("!busy:example.com")
	shouldPushDismiss(quiet)
	shouldPushDismiss(busy)
	markMessagePushed(busy)
	if shouldPushDismiss(quiet) {
		t.Fatal("a message in another room must not make this room's dismissal pushable")
	}
	if !shouldPushDismiss(busy) {
		t.Fatal("the room with the message push must get its dismissal")
	}
}
