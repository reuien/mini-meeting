package model

import "time"

type MsgStatus string

const (
	MsgUnread MsgStatus = "unread"
	MsgRead   MsgStatus = "read"
)

type Msg struct {
	ID          string    `bson:"_id" json:"id"`
	ChatID      string    `bson:"chat_id" json:"chat_id"`
	RoomID      string    `bson:"room_id" json:"room_id"`
	RecipientID string    `bson:"recipient_id,omitempty" json:"recipient_id,omitempty"`
	Status      MsgStatus `bson:"status,omitempty" json:"status,omitempty"`
	SenderID    string    `bson:"sender_id" json:"sender_id"`
	Type        string    `bson:"type" json:"type"`
	Content     string    `bson:"content" json:"content"`
	CreatedAt   time.Time `bson:"created_at" json:"created_at"`
}
