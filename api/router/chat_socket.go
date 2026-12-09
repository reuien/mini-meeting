package router

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/v2/bson"

	"mini-meeting/backend/model"
)

type chatEvent struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

type chatSubscriber struct {
	userID string
	events chan chatEvent
	cancel context.CancelFunc
}

type chatHub struct {
	mu    sync.Mutex
	rooms map[string]map[*chatSubscriber]struct{}
}

func (h *chatHub) subscribe(roomID string, sub *chatSubscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms[roomID] == nil {
		h.rooms[roomID] = make(map[*chatSubscriber]struct{})
	}
	h.rooms[roomID][sub] = struct{}{}
}

func (h *chatHub) unsubscribe(roomID string, sub *chatSubscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.rooms[roomID], sub)
	if len(h.rooms[roomID]) == 0 {
		delete(h.rooms, roomID)
	}
}

func (h *chatHub) publish(kind string, msg model.Msg) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.rooms[msg.RoomID] {
		isSender := sub.userID == msg.SenderID
		if msg.RecipientID != "" && !isSender && sub.userID != msg.RecipientID {
			continue
		}
		var data any
		switch kind {
		case "chat:read":
			if !isSender {
				continue
			}
			data = gin.H{"id": msg.ID, "status": model.MsgRead}
		case "chat:recalled":
			data = gin.H{"id": msg.ID}
		default:
			view := msg
			if !isSender {
				view.Status = ""
			}
			data = view
		}
		select {
		case sub.events <- chatEvent{Type: kind, Data: data}:
		default:
			sub.cancel()
		}
	}
}

func (h chatHandler) socket(c *gin.Context) {
	roomID, ok := h.activeRoom(c)
	if !ok {
		return
	}
	token, err := c.Cookie(sessionCookie)
	if err != nil || token == "" {
		c.Status(http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(conn.CloseRead(c.Request.Context()))
	defer cancel()
	sub := &chatSubscriber{userID: c.GetString("userID"), events: make(chan chatEvent, 32), cancel: cancel}
	h.hub.subscribe(roomID, sub)
	defer h.hub.unsubscribe(roomID, sub)

	if !h.writeSocketEvent(ctx, conn, roomID, sub.userID, token, chatEvent{Type: "chat:ready", Data: gin.H{}}) {
		return
	}
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			check, done := context.WithTimeout(ctx, 5*time.Second)
			valid := h.socketMember(check, roomID, sub.userID, token)
			if valid {
				valid = conn.Ping(check) == nil
			}
			done()
			if !valid {
				return
			}
		case event := <-sub.events:
			if !h.writeSocketEvent(ctx, conn, roomID, sub.userID, token, event) {
				return
			}
		}
	}
}

func (h chatHandler) socketMember(ctx context.Context, roomID, userID, token string) bool {
	id, err := h.sessions.Get(ctx, sessionPrefix+token).Result()
	return err == nil && id == userID && h.rooms.FindOne(ctx, bson.M{
		"_id": roomID, "ended_at": nil, "member_ids": userID,
	}).Err() == nil
}

func (h chatHandler) writeSocketEvent(ctx context.Context, conn *websocket.Conn, roomID, userID, token string, event chatEvent) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return h.socketMember(ctx, roomID, userID, token) && wsjson.Write(ctx, conn, event) == nil
}
