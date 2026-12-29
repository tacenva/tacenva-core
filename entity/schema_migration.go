package entity

import "time"

type SchemaMigration struct {
	Module    string    `gorm:"primaryKey"`
	Version   int       `gorm:"primaryKey"`
	Name      string    `gorm:"not null"`
	AppliedAt time.Time `gorm:"not null"`
}

func (SchemaMigration) TableName() string {
	return "schema_migrations"
}
