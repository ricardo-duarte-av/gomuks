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

// Dismissals pushed only where they can clear something, which only this fork does. A dismissal
// is sent when a room's notification count reaches zero, and also on every read receipt of our
// own (aef9edf6), since the old count is sometimes already zero by then. With another client open
// (the web frontend reading rooms as messages arrive), that is a dismissal for nearly every room
// looked at, almost none of which have a notification on the device, and each one is a
// high-priority push (5c9d12c8) that wakes it from Doze. So a room's dismissal is pushed only if
// a message push went out for it since its last dismissal. Rooms not seen since gomuks started
// get theirs once, as the device may still show a notification from before. Only pushes are
// filtered: the sync event and the desktop channel get every dismissal, as before.

import (
	"sync"

	"maunium.net/go/mautrix/id"
)

// messagePushed maps a room ID to true when a message push went out for it since its last pushed
// dismissal, false when its dismissal was pushed since (and nothing new). Absent: not seen since
// gomuks started.
var messagePushed sync.Map

// markMessagePushed notes that a message push is going out for the room.
func markMessagePushed(roomID id.RoomID) {
	messagePushed.Store(roomID, true)
}

// shouldPushDismiss reports whether the room's dismissal should be pushed, and notes that it was.
func shouldPushDismiss(roomID id.RoomID) bool {
	pending, seen := messagePushed.Swap(roomID, false)
	return !seen || pending.(bool)
}
