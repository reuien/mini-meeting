package router

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestConversationIDIsolation(t *testing.T) {
	private := conversationID("room-one", "alice", "bob")
	if private != conversationID("room-one", "bob", "alice") {
		t.Fatal("both participants must share the same private conversation")
	}
	for _, other := range []string{
		conversationID("room-one", "alice", ""),
		conversationID("room-one", "alice", "charlie"),
		conversationID("room-two", "alice", "bob"),
	} {
		if other == private {
			t.Fatal("distinct conversations shared an ID")
		}
	}
	if conversationID("room-one", "alice", "") != conversationID("room-one", "bob", "") {
		t.Fatal("all public messages in a meeting must share the same conversation")
	}
}

func TestChatRoutesRejectInvalidMeetingNumber(t *testing.T) {
	h := chatHandler{}
	r := gin.New()
	r.GET("/rooms/:roomKey/chats", h.list)
	r.POST("/rooms/:roomKey/chat", h.send)
	r.POST("/rooms/:roomKey/chats/:messageID/read", h.read)
	r.DELETE("/rooms/:roomKey/chats/:messageID", h.recall)
	for _, route := range r.Routes() {
		t.Run(route.Method+route.Path, func(t *testing.T) {
			path := strings.NewReplacer(":roomKey", "room-uuid", ":messageID", "message").Replace(route.Path)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(route.Method, path, nil))
			if w.Code != 400 || !strings.Contains(w.Body.String(), "meeting number must be 8 digits") {
				t.Fatalf("got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}
