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

type chatHandler struct {
	rooms, messages *mongo.Collection
	sessions        *redis.Client
}

type chatRecall struct {
	MessageID   string    `json:"message_id"`
	SessionHash string    `json:"session_hash"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func registerChat(ctx context.Context, rooms gin.IRoutes, db *mongo.Database, sessions *redis.Client) error {
	h := chatHandler{db.Collection(util.RoomCollection), db.Collection("messages"), sessions}
	if _, err := h.messages.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "room_id", Value: 1}, {Key: "created_at", Value: 1}, {Key: "_id", Value: 1}},
	}); err != nil {
		return err
	}
	rooms.GET("/:roomKey/chats", h.list)
	rooms.POST("/:roomKey/chat", h.send)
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

func (h chatHandler) list(c *gin.Context) {
	roomID, ok := h.activeRoom(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	cursor, err := h.messages.Find(ctx, bson.M{"room_id": roomID},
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
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"messages": messages})
}

func (h chatHandler) send(c *gin.Context) {
	roomID, ok := h.activeRoom(c)
	if !ok {
		return
	}
	var input struct {
		Content string `json:"content"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	if err := c.ShouldBindJSON(&input); err != nil ||
		strings.TrimSpace(input.Content) == "" || utf8.RuneCountInString(input.Content) > 2000 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "content must contain 1 to 2000 characters"})
		return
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
		ID: id.String(), RoomID: roomID, SenderID: c.GetString("userID"),
		Type: "text", Content: input.Content, CreatedAt: time.Now().UTC().Truncate(time.Millisecond),
	}
	expiresAt := msg.CreatedAt.Add(chatRecallWindow)
	metadata, err := json.Marshal(chatRecall{msg.ID, hex.EncodeToString(fingerprint[:]), expiresAt})
	if err != nil {
		serverError(c)
		return
	}
	ctx := c.Request.Context()
	if err := h.sessions.Set(ctx, "meeting:chat:recall:"+msg.ID, metadata, time.Until(expiresAt)).Err(); err != nil {
		serverError(c)
		return
	}
	if _, err := h.messages.InsertOne(ctx, msg); err != nil {
		serverError(c)
		return
	}
	c.JSON(http.StatusCreated, msg)
}
