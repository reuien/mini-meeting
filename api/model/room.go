package model

import "time"

type Room struct {
	MeetingNumber string     `bson:"meeting_number,omitempty" json:"meeting_number,omitempty"`
	ID            string     `bson:"_id" json:"id"`
	HostID        string     `bson:"host_id" json:"host_id"`
	OwnerID       string     `bson:"owner_id" json:"owner_id"`
	MemberIDs     []string   `bson:"member_ids" json:"member_ids"`
	CreatedAt     time.Time  `bson:"created_at" json:"created_at"`
	EndedAt       *time.Time `bson:"ended_at" json:"ended_at"`
}
