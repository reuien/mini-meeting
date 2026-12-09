package router

import (
	"context"
	"testing"

	"mini-meeting/backend/model"
)

func TestPrivateChatSocketAudience(t *testing.T) {
	hub := chatHub{rooms: make(map[string]map[*chatSubscriber]struct{})}
	add := func(roomID, userID string) *chatSubscriber {
		_, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		sub := &chatSubscriber{userID: userID, events: make(chan chatEvent, 4), cancel: cancel}
		hub.subscribe(roomID, sub)
		return sub
	}
	sender := add("room", "a")
	receiver := add("room", "b")
	host := add("room", "host")
	other := add("other", "b")
	msg := model.Msg{RoomID: "room", SenderID: "a", RecipientID: "b", Status: model.MsgUnread}

	take := func(sub *chatSubscriber, kind string) chatEvent {
		t.Helper()
		select {
		case event := <-sub.events:
			if event.Type != kind {
				t.Fatalf("event type = %q, want %q", event.Type, kind)
			}
			return event
		default:
			t.Fatalf("user %s did not receive %s", sub.userID, kind)
			return chatEvent{}
		}
	}
	hub.publish("chat:message", msg)
	if take(sender, "chat:message").Data.(model.Msg).Status != model.MsgUnread ||
		take(receiver, "chat:message").Data.(model.Msg).Status != "" {
		t.Fatal("read status must only be visible to sender")
	}
	hub.publish("chat:read", msg)
	take(sender, "chat:read")
	hub.publish("chat:recalled", msg)
	take(sender, "chat:recalled")
	take(receiver, "chat:recalled")
	if len(receiver.events)+len(host.events)+len(other.events) != 0 {
		t.Fatal("private event reached an unauthorized subscriber")
	}
}
