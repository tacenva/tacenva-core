package app

import (
	"fmt"
	"time"

	"github.com/tacenva/tacenva-core/entity"
	"gorm.io/gorm"
)

const (
	migrationModule        = "tacenva-core"
	migrationLatestVersion = 1
)

func Migrate(db *gorm.DB) error {
	if err := db.Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		return err
	}

	if !db.Migrator().HasTable(&entity.SchemaMigration{}) {
		if err := db.Migrator().CreateTable(&entity.SchemaMigration{}); err != nil {
			return err
		}
	}

	return db.Transaction(func(tx *gorm.DB) error {
		var currentVersion int

		if err := tx.Model(&entity.SchemaMigration{}).
			Where("module = ?", migrationModule).
			Select("COALESCE(MAX(version), 0)").
			Scan(&currentVersion).Error; err != nil {
			return err
		}

		if currentVersion == migrationLatestVersion {
			return nil
		}

		if currentVersion > migrationLatestVersion {
			return fmt.Errorf(
				"database migration version %d is newer than supported version %d for %s",
				currentVersion,
				migrationLatestVersion,
				migrationModule,
			)
		}

		if currentVersion == 0 {
			models := []any{
				&entity.AccessUnit{},
				&entity.AccessGroup{},
				&entity.AccessGroupHierarchy{},
				&entity.AccessGroupKey{},
				&entity.User{},
				&entity.SyncChange{},
				&entity.SyncState{},
			}

			schemaExists := true

			for _, model := range models {
				if !tx.Migrator().HasTable(model) {
					schemaExists = false
					break
				}
			}

			if !schemaExists {
				if err := tx.AutoMigrate(models...); err != nil {
					return err
				}
			}

			migrationName := "baseline_existing_schema"
			if !schemaExists {
				migrationName = "initial_schema"
			}

			return tx.Create(&entity.SchemaMigration{
				Module:    migrationModule,
				Version:   1,
				Name:      migrationName,
				AppliedAt: time.Now(),
			}).Error
		}

		return fmt.Errorf(
			"no migration available for %s from version %d",
			migrationModule,
			currentVersion,
		)
	})
}
