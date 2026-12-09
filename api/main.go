package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"mini-meeting/backend/router"
	"mini-meeting/backend/util"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := util.ConnectMongo(ctx)
	if err != nil {
		return err
	}
	defer db.Client().Disconnect(context.Background())

	sessions, err := util.ConnectRedis(ctx)
	if err != nil {
		return err
	}
	defer sessions.Close()

	r := gin.Default()
	api := r.Group("/api")
	if err := router.RegisterAuth(ctx, api, db, sessions, os.Getenv("COOKIE_SECURE") == "true"); err != nil {
		return err
	}
	if err := router.RegisterRooms(ctx, api, db, sessions); err != nil {
		return err
	}
	return r.Run("127.0.0.1:9001")
}
