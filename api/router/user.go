package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/crypto/bcrypt"

	"mini-meeting/backend/model"
	"mini-meeting/backend/util"
)

const sessionCookie = "meeting_session"
const sessionLifetime = 24 * time.Hour

type auth struct {
	users        *mongo.Collection
	sessions     *redis.Client
	secureCookie bool
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

const sessionPrefix = "meeting:session:"

func RegisterAuth(ctx context.Context, r gin.IRouter, db *mongo.Database, sessions *redis.Client, secureCookie bool) error {
	a := auth{db.Collection(util.UserCollection), sessions, secureCookie}
	if _, err := a.users.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "username", Value: 1}},
		Options: options.Index().SetUnique(true),
	}); err != nil {
		return err
	}
	r.POST("/signin", a.SignIn)
	r.POST("/login", a.Login)
	r.POST("/logout", a.Logout)
	r.POST("/signout", a.SignOut)
	r.GET("/me", a.me)
	return nil
}

func readCredentials(c *gin.Context) (credentials, bool) {
	var input credentials
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	err := c.ShouldBindJSON(&input)
	input.Username = strings.TrimSpace(input.Username)
	if err != nil || len(input.Username) == 0 || len(input.Username) > 64 ||
		len(input.Password) == 0 || len(input.Password) > 72 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid username or password"})
		return input, false
	}
	return input, true
}

func (a auth) SignIn(c *gin.Context) {
	input, ok := readCredentials(c)
	if !ok {
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		serverError(c)
		return
	}
	id, err := uuid.NewRandom()
	if err != nil {
		serverError(c)
		return
	}
	user := model.User{ID: id.String(), Username: input.Username, PasswordHash: string(hash)}
	_, err = a.users.InsertOne(c.Request.Context(), user)
	switch {
	case mongo.IsDuplicateKeyError(err):
		c.JSON(http.StatusConflict, gin.H{"error": "username already exists"})
	case err != nil:
		serverError(c)
	default:
		c.JSON(http.StatusCreated, user)
	}
}

func (a auth) Login(c *gin.Context) {
	input, ok := readCredentials(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	var user model.User
	err := a.users.FindOne(ctx, bson.M{"username": input.Username}).Decode(&user)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		serverError(c)
		return
	}
	if err != nil || bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(input.Password)) != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid username or password"})
		return
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		serverError(c)
		return
	}
	token := hex.EncodeToString(raw[:])
	if err := a.sessions.Set(ctx, sessionPrefix+token, user.ID, sessionLifetime).Err(); err != nil {
		serverError(c)
		return
	}
	a.setCookie(c, token, int(sessionLifetime.Seconds()))
	c.JSON(http.StatusOK, user)
}

func (a auth) Logout(c *gin.Context) {
	if token, err := c.Cookie(sessionCookie); err == nil && token != "" {
		if err := a.sessions.Del(c.Request.Context(), sessionPrefix+token).Err(); err != nil {
			serverError(c)
			return
		}
	}
	a.setCookie(c, "", -1)
	c.Status(http.StatusNoContent)
}

func (a auth) SignOut(c *gin.Context) {
	a.Logout(c)
}

func (a auth) currentUserID(c *gin.Context) (string, error) {
	token, err := c.Cookie(sessionCookie)
	if err != nil || token == "" {
		return "", redis.Nil
	}
	return a.sessions.Get(c.Request.Context(), sessionPrefix+token).Result()
}

func (a auth) me(c *gin.Context) {
	ctx := c.Request.Context()
	userID, err := a.currentUserID(c)
	var user model.User
	if err == nil {
		err = a.users.FindOne(ctx, bson.M{"_id": userID}).Decode(&user)
	}
	switch {
	case errors.Is(err, redis.Nil), errors.Is(err, mongo.ErrNoDocuments):
		c.Status(http.StatusUnauthorized)
	case err != nil:
		serverError(c)
	default:
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, user)
	}
}

func (a auth) setCookie(c *gin.Context, token string, maxAge int) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(sessionCookie, token, maxAge, "/", "", a.secureCookie, true)
}

func serverError(c *gin.Context) {
	c.JSON(http.StatusInternalServerError, gin.H{"error": "server error"})
}
