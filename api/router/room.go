package router

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"mini-meeting/backend/model"
	"mini-meeting/backend/util"
)

var meetingNumberPattern = regexp.MustCompile(`^[0-9]{8}$`)

type roomHandler struct {
	rooms *mongo.Collection
	users *mongo.Collection
}

func RegisterRooms(ctx context.Context, r gin.IRouter, db *mongo.Database, sessions *redis.Client) error {
	h := roomHandler{rooms: db.Collection(util.RoomCollection), users: db.Collection(util.UserCollection)}
	_, err := h.rooms.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "member_ids", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("active_member_unique").
			SetPartialFilterExpression(bson.M{"ended_at": nil, "member_ids.0": bson.M{"$exists": true}}),
	})
	if err != nil {
		return err
	}
	if _, err := h.rooms.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "meeting_number", Value: 1}},
		Options: options.Index().SetUnique(true).SetSparse(true),
	}); err != nil {
		return err
	}
	a := auth{sessions: sessions}
	rooms := r.Group("/rooms", func(c *gin.Context) {
		userID, err := a.currentUserID(c)
		switch {
		case errors.Is(err, redis.Nil):
			c.AbortWithStatus(http.StatusUnauthorized)
		case err != nil:
			serverError(c)
			c.Abort()
		default:
			c.Set("userID", userID)
		}
	})
	rooms.POST("", h.create)
	rooms.POST("/:roomKey/join", h.join)
	rooms.GET("/:roomKey/members", h.members)
	rooms.POST("/:roomKey/leave", h.leave)
	rooms.POST("/:roomKey/end", h.end)
	return registerChat(ctx, rooms, db, sessions)
}

func (h roomHandler) create(c *gin.Context) {
	for range 10 {
		id, err := uuid.NewRandom()
		if err != nil {
			serverError(c)
			return
		}
		hash := sha256.Sum256(id[:])
		number := binary.BigEndian.Uint64(hash[:8]) % 100_000_000
		room := model.Room{
			ID: id.String(), MeetingNumber: fmt.Sprintf("%08d", number),
			OwnerID: c.GetString("userID"), HostID: c.GetString("userID"), MemberIDs: []string{},
			CreatedAt: time.Now().UTC(),
		}
		_, err = h.rooms.InsertOne(c.Request.Context(), room)
		if mongo.IsDuplicateKeyError(err) {
			continue
		}
		if err != nil {
			serverError(c)
			return
		}
		c.JSON(http.StatusCreated, room)
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"error": "could not allocate meeting number"})
}

// Rooms created before host_id was introduced use their creator as host.
func roomHost() bson.M {
	return bson.M{"$ifNull": bson.A{"$host_id", "$owner_id"}}
}

func (h roomHandler) join(c *gin.Context) {
	number := c.Param("roomKey")
	if !meetingNumberPattern.MatchString(number) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "meeting number must be 8 digits"})
		return
	}
	var room model.Room
	err := h.rooms.FindOneAndUpdate(c.Request.Context(),
		bson.M{"meeting_number": number, "ended_at": nil},
		mongo.Pipeline{{{Key: "$set", Value: bson.M{
			"member_ids": bson.M{"$cond": bson.A{
				bson.M{"$in": bson.A{c.GetString("userID"), "$member_ids"}},
				"$member_ids",
				bson.M{"$concatArrays": bson.A{"$member_ids", bson.A{c.GetString("userID")}}},
			}},
			"host_id": bson.M{"$cond": bson.A{
				bson.M{"$eq": bson.A{roomHost(), ""}}, c.GetString("userID"), roomHost(),
			}},
		}}}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&room)
	switch {
	case mongo.IsDuplicateKeyError(err):
		c.JSON(http.StatusConflict, gin.H{"error": "already in another room"})
	case errors.Is(err, mongo.ErrNoDocuments):
		c.JSON(http.StatusNotFound, gin.H{"error": "active room not found"})
	case err != nil:
		serverError(c)
	default:
		c.JSON(http.StatusOK, room)
	}
}

func (h roomHandler) members(c *gin.Context) {
	number := c.Param("roomKey")
	if !meetingNumberPattern.MatchString(number) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "meeting number must be 8 digits"})
		return
	}

	ctx := c.Request.Context()
	var room model.Room
	err := h.rooms.FindOne(ctx, bson.M{
		"meeting_number": number, "ended_at": nil, "member_ids": c.GetString("userID"),
	}).Decode(&room)
	if errors.Is(err, mongo.ErrNoDocuments) {
		c.JSON(http.StatusNotFound, gin.H{"error": "active joined room not found"})
		return
	}
	if err != nil {
		serverError(c)
		return
	}

	cursor, err := h.users.Find(ctx, bson.M{"_id": bson.M{"$in": room.MemberIDs}},
		options.Find().SetProjection(bson.M{"_id": 1, "username": 1, "name": 1}))
	if err != nil {
		serverError(c)
		return
	}
	var users []model.User
	if err := cursor.All(ctx, &users); err != nil {
		serverError(c)
		return
	}
	byID := make(map[string]model.User, len(users))
	for _, user := range users {
		byID[user.ID] = user
	}
	members := make([]model.User, 0, len(users))
	for _, id := range room.MemberIDs {
		if user, ok := byID[id]; ok {
			members = append(members, user)
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"members": members})
}

func (h roomHandler) leave(c *gin.Context) {
	number := c.Param("roomKey")
	if !meetingNumberPattern.MatchString(number) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "meeting number must be 8 digits"})
		return
	}

	userID := c.GetString("userID")
	action := c.Query("action")
	if action == "end" {
		h.end(c)
		return
	}
	if action != "" && action != "leave" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid leave action"})
		return
	}

	filter := bson.M{"meeting_number": number, "ended_at": nil}
	if action == "" {
		filter["$expr"] = bson.M{"$ne": bson.A{roomHost(), userID}}
	}
	var room model.Room
	err := h.rooms.FindOneAndUpdate(c.Request.Context(), filter, mongo.Pipeline{
		{{Key: "$set", Value: bson.M{
			"member_ids": bson.M{"$filter": bson.M{
				"input": "$member_ids", "cond": bson.M{"$ne": bson.A{"$$this", userID}},
			}},
		}}},
		{{Key: "$set", Value: bson.M{
			"host_id": bson.M{"$cond": bson.A{
				bson.M{"$eq": bson.A{roomHost(), userID}},
				bson.M{"$ifNull": bson.A{bson.M{"$arrayElemAt": bson.A{"$member_ids", 0}}, ""}},
				roomHost(),
			}},
		}}},
	}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&room)

	if action == "" && errors.Is(err, mongo.ErrNoDocuments) {
		hostErr := h.rooms.FindOne(c.Request.Context(), bson.M{
			"meeting_number": number, "ended_at": nil,
			"$expr": bson.M{"$eq": bson.A{roomHost(), userID}},
		}).Err()
		if hostErr == nil {
			c.JSON(http.StatusConflict, gin.H{
				"code": "host_leave_confirmation", "error": "请选择退出会议或退出并结束会议",
				"actions": []string{"leave", "end"},
			})
			return
		}
		if !errors.Is(hostErr, mongo.ErrNoDocuments) {
			serverError(c)
			return
		}
	}

	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		c.JSON(http.StatusNotFound, gin.H{"error": "active room not found"})
	case err != nil:
		serverError(c)
	default:
		c.JSON(http.StatusOK, room)
	}
}

func (h roomHandler) end(c *gin.Context) {
	key := c.Param("roomKey")
	filter := bson.M{"ended_at": nil,
		"$expr": bson.M{"$eq": bson.A{roomHost(), c.GetString("userID")}},
	}
	if meetingNumberPattern.MatchString(key) {
		filter["meeting_number"] = key
	} else {
		filter["_id"] = key
	}

	var room model.Room
	err := h.rooms.FindOneAndUpdate(c.Request.Context(),
		filter,
		bson.M{"$set": bson.M{"ended_at": time.Now().UTC(), "member_ids": []string{}, "host_id": ""}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&room)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		c.JSON(http.StatusNotFound, gin.H{"error": "active room hosted by you not found"})
	case err != nil:
		serverError(c)
	default:
		c.JSON(http.StatusOK, room)
	}
}
