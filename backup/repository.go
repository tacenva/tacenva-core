package backup

import (
	"fmt"
	"time"

	"github.com/tacenva/tacenva-core/entity"
	"gorm.io/gorm"
)

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{
		db: db,
	}
}

func (r *Repository) RecoverUnfinished() error {
	return r.db.Model(&entity.Checkpoint{}).
		Where("status IN ?", []string{
			entity.StatusPrepare,
			entity.StatusRunning,
		}).
		Update("status", entity.StatusFailed).Error
}

func (r *Repository) Create(checkpoint *entity.Checkpoint) error {
	return r.db.Create(checkpoint).Error
}

func (r *Repository) Start(checkpointName string) error {
	result := r.db.Model(&entity.Checkpoint{}).
		Where(
			"checkpoint_name = ? AND status = ?",
			checkpointName,
			entity.StatusPrepare,
		).
		Update("status", entity.StatusRunning)

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("checkpoint is not in prepare state")
	}

	return nil
}

func (r *Repository) Finish(checkpointName string) error {
	return r.updateStatus(checkpointName, entity.StatusFinish)
}

func (r *Repository) Fail(checkpointName string) error {
	return r.updateStatus(checkpointName, entity.StatusFailed)
}

func (r *Repository) updateStatus(checkpointName, status string) error {
	return r.db.Model(&entity.Checkpoint{}).
		Where(
			"checkpoint_name = ? AND status = ?",
			checkpointName,
			entity.StatusRunning,
		).
		Update("status", status).Error
}

func (r *Repository) GetLatest() (*entity.Checkpoint, error) {
	var checkpoint entity.Checkpoint

	err := r.db.
		Order("created_at DESC").
		Order("id DESC").
		First(&checkpoint).Error

	if err != nil {
		return nil, err
	}

	return &checkpoint, nil
}

func (r *Repository) HasActive() (bool, error) {
	var count int64

	err := r.db.Model(&entity.Checkpoint{}).
		Where(
			"status IN ?",
			[]string{
				entity.StatusPrepare,
				entity.StatusRunning,
			},
		).
		Count(&count).Error

	return count > 0, err
}

func (r *Repository) List(
	startDate *time.Time,
	endDate *time.Time,
) ([]entity.Checkpoint, error) {
	var checkpoints []entity.Checkpoint

	query := r.db.Model(&entity.Checkpoint{})

	if startDate != nil {
		query = query.Where("created_at >= ?", *startDate)
	}

	if endDate != nil {
		query = query.Where("created_at < ?", endDate.AddDate(0, 0, 1))
	}

	err := query.
		Order("created_at DESC").
		Order("id DESC").
		Find(&checkpoints).Error

	if err != nil {
		return nil, err
	}

	return checkpoints, nil
}

func (r *Repository) Delete(checkpointName string) error {
	result := r.db.
		Where("checkpoint_name = ? AND status NOT IN ?",
			checkpointName,
			[]string{entity.StatusPrepare, entity.StatusRunning},
		).
		Delete(&entity.Checkpoint{})

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("checkpoint not found or still active")
	}

	return nil
}

func (r *Repository) GetByName(checkpointName string) (*entity.Checkpoint, error) {
	var checkpoint entity.Checkpoint

	err := r.db.
		Where("checkpoint_name = ?", checkpointName).
		First(&checkpoint).Error

	if err != nil {
		return nil, err
	}

	return &checkpoint, nil
}
