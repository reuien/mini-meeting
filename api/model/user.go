package model

type User struct {
	ID           string `bson:"_id" json:"id"`
	Username     string `bson:"username" json:"username"`
	Name         string `bson:"name,omitempty" json:"name,omitempty"`
	PasswordHash string `bson:"password_hash" json:"-"`
}
