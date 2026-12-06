package entity

import "time"

const (
	StatusPrepare       = "prepare"
	StatusRunning       = "running"
	StatusFinish        = "finish"
	StatusFailed        = "failed"
	StatusRestoring     = "restoring"
	StatusRestored      = "restored"
	StatusRestoreFailed = "restore_failed"
)

type Checkpoint struct {
	ID             uint      `gorm:"primaryKey"`
	CheckpointName string    `gorm:"not null;uniqueIndex"`
	SHA256         string    `gorm:"size:64" json:"sha256"`
	Status         string    `gorm:"not null;index"`
	CreatedAt      time.Time `gorm:"not null"`
}
