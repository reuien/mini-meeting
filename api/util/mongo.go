package util

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/joho/godotenv"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	UserCollection   = "user"
	MemberCollection = "memeber"
	RoomCollection   = "room"
)

func ConnectMongo(ctx context.Context) (*mongo.Database, error) {
	if err := godotenv.Load(".env"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load .env: %w", err)
	}

	uri := strings.TrimSpace(os.Getenv("MONGODB_URI"))
	name := strings.TrimSpace(os.Getenv("MONGODB_DATABASE"))
	if uri == "" || name == "" {
		return nil, errors.New("MONGODB_URI and MONGODB_DATABASE are required")
	}

	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("connect MongoDB: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, fmt.Errorf("ping MongoDB: %w", err)
	}
	return client.Database(name), nil
}
