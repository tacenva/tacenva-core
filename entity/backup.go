package entity

import "time"

const (
	StatusPrepare = "prepare"
	StatusRunning = "running"
	StatusFinish  = "finish"
	StatusFailed  = "failed"
)

type Checkpoint struct {
	ID             uint      `gorm:"primaryKey"`
	CheckpointName string    `gorm:"not null;uniqueIndex"`
	SHAValue       *string   `gorm:"column:sha_value"`
	Status         string    `gorm:"not null;index"`
	CreatedAt      time.Time `gorm:"not null"`
}

// func (Checkpoint) TableName() string {
// 	return "checkpoints"
// }
