package example

import "time"

type Example struct {
	ID        string `gorm:"primaryKey"`
	Username  string
	AvaKey    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (Example) TableName() string { return "examples" }
