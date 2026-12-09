package router

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"mini-meeting/backend/model"
	"mini-meeting/backend/util"
)

const chatRecallWindow = 3 * time.Minute
const chatRecallPrefix = "meeting:chat:recall:"

type chatHandler struct {
	rooms, messages *mongo.Collection
	sessions        *redis.Client
	hub             *chatHub
}

type chatRecall struct {
	MessageID   string    `json:"message_id"`
	SessionHash string    `json:"session_hash"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func registerChat(ctx context.Context, rooms gin.IRoutes, db *mongo.Database, sessions *redis.Client) error {
	h := chatHandler{db.Collection(util.RoomCollection), db.Collection("messages"), sessions, &chatHub{rooms: make(map[string]map[*chatSubscriber]struct{})}}
	if _, err := h.messages.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "room_id", Value: 1}, {Key: "created_at", Value: 1}, {Key: "_id", Value: 1}},
	}); err != nil {
		return err
	}
	rooms.GET("/:roomKey/chat/ws", h.socket)
	rooms.GET("/:roomKey/chats", h.list)
	rooms.POST("/:roomKey/chat", h.send)
	rooms.POST("/:roomKey/chats/:messageID/read", h.read)
	rooms.DELETE("/:roomKey/chats/:messageID", h.recall)
	return nil
}

func (h chatHandler) activeRoom(c *gin.Context) (string, bool) {
	number := c.Param("roomKey")
	if !meetingNumberPattern.MatchString(number) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "meeting number must be 8 digits"})
		return "", false
	}
	filter := bson.M{"meeting_number": number, "ended_at": nil, "member_ids": c.GetString("userID")}
	var room model.Room
	err := h.rooms.FindOne(c.Request.Context(), filter,
		options.FindOne().SetProjection(bson.M{"_id": 1})).Decode(&room)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		c.JSON(http.StatusNotFound, gin.H{"error": "active joined room not found"})
		return "", false
	case err != nil:
		serverError(c)
		return "", false
	default:
		return room.ID, true
	}
}

func conversationID(roomID, senderID, recipientID string) string {
	if recipientID == "" {
		return "public:" + roomID
	}
	if senderID > recipientID {
		senderID, recipientID = recipientID, senderID
	}
	return "private:" + roomID + ":" + senderID + ":" + recipientID
}

func (h chatHandler) list(c *gin.Context) {
	roomID, ok := h.activeRoom(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	userID := c.GetString("userID")
	filter := bson.M{"room_id": roomID, "recipient_id": nil}
	if peerID := c.Query("peer_id"); peerID != "" {
		if peerID == userID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "peer must be another user"})
			return
		}
		delete(filter, "recipient_id")
		filter["$or"] = bson.A{
			bson.M{"sender_id": userID, "recipient_id": peerID},
			bson.M{"sender_id": peerID, "recipient_id": userID},
		}
	}
	cursor, err := h.messages.Find(ctx, filter,
		options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}))
	if err != nil {
		serverError(c)
		return
	}
	messages := make([]model.Msg, 0)
	if err := cursor.All(ctx, &messages); err != nil {
		serverError(c)
		return
	}
	for i := range messages {
		if messages[i].ChatID == "" {
			messages[i].ChatID = conversationID(roomID, messages[i].SenderID, messages[i].RecipientID)
		}
		if messages[i].SenderID != userID {
			messages[i].Status = ""
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"messages": messages})
}

func (h chatHandler) send(c *gin.Context) {
	roomID, ok := h.activeRoom(c)
	if !ok {
		return
	}
	var input struct {
		Content     string `json:"content"`
		RecipientID string `json:"recipient_id"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	if err := c.ShouldBindJSON(&input); err != nil ||
		strings.TrimSpace(input.Content) == "" || utf8.RuneCountInString(input.Content) > 2000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "content must contain 1 to 2000 characters"})
		return
	}

	ctx := c.Request.Context()
	userID := c.GetString("userID")
	if input.RecipientID != "" {
		if input.RecipientID == userID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "recipient must be another user"})
			return
		}
		err := h.rooms.FindOne(ctx, bson.M{
			"_id": roomID, "ended_at": nil,
			"member_ids": bson.M{"$all": bson.A{userID, input.RecipientID}},
		}).Err()
		if errors.Is(err, mongo.ErrNoDocuments) {
			c.JSON(http.StatusNotFound, gin.H{"error": "recipient or sender is no longer in the meeting"})
			return
		}
		if err != nil {
			serverError(c)
			return
		}
	}

	id, err := uuid.NewRandom()
	if err != nil {
		serverError(c)
		return
	}
	token, err := c.Cookie(sessionCookie)
	if err != nil || token == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
		return
	}
	fingerprint := sha256.Sum256([]byte(token))
	msg := model.Msg{
		ID: id.String(), ChatID: conversationID(roomID, userID, input.RecipientID), RoomID: roomID, SenderID: userID, RecipientID: input.RecipientID,
		Type: "text", Content: input.Content, CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	if msg.RecipientID != "" {
		msg.Status = model.MsgUnread
	}
	expiresAt := msg.CreatedAt.Add(chatRecallWindow)
	metadata, err := json.Marshal(chatRecall{msg.ID, hex.EncodeToString(fingerprint[:]), expiresAt})
	if err != nil {
		serverError(c)
		return
	}
	if err := h.sessions.Set(ctx, chatRecallPrefix+msg.ID, metadata, time.Until(expiresAt)).Err(); err != nil {
		serverError(c)
		return
	}
	if _, err := h.messages.InsertOne(ctx, msg); err != nil {
		serverError(c)
		return
	}
	h.hub.publish("chat:message", msg)
	c.JSON(http.StatusCreated, msg)
}

func (h chatHandler) read(c *gin.Context) {
	roomID, ok := h.activeRoom(c)
	if !ok {
		return
	}
	var msg model.Msg
	err := h.messages.FindOneAndUpdate(c.Request.Context(), bson.M{
		"_id": c.Param("messageID"), "room_id": roomID, "recipient_id": c.GetString("userID"),
	}, bson.M{"$set": bson.M{"status": model.MsgRead}}).Decode(&msg)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		c.JSON(http.StatusNotFound, gin.H{"error": "message not found"})
	case err != nil:
		serverError(c)
	default:
		if msg.Status != model.MsgRead {
			h.hub.publish("chat:read", msg)
		}
		c.Status(http.StatusNoContent)
	}
}

func (h chatHandler) recall(c *gin.Context) {
	roomID, ok := h.activeRoom(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	id := c.Param("messageID")
	filter := bson.M{
		"_id": id, "room_id": roomID, "sender_id": c.GetString("userID"),
		"$expr": bson.M{"$gt": bson.A{
			"$created_at", bson.M{"$subtract": bson.A{"$$NOW", chatRecallWindow.Milliseconds()}},
		}},
	}
	var msg model.Msg
	err := h.messages.FindOneAndDelete(ctx, filter).Decode(&msg)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		c.JSON(http.StatusNotFound, gin.H{"error": "message not found or recall window expired"})
	case err != nil:
		serverError(c)
	default:
		h.hub.publish("chat:recalled", msg)
		// MongoDB has already removed the message. The key also expires on its own.
		_ = h.sessions.Del(ctx, chatRecallPrefix+id).Err()
		c.Status(http.StatusNoContent)
	}
}
