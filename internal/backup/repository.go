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

func (r *Repository) Finish(checkpointName, sha256 string) error {
	result := r.db.Model(&entity.Checkpoint{}).
		Where(
			"checkpoint_name = ? AND status = ?",
			checkpointName,
			entity.StatusRunning,
		).
		Updates(map[string]any{
			"status": entity.StatusFinish,
			"sha256": sha256,
		})

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("checkpoint is not in running state")
	}

	return nil
}

func (r *Repository) Fail(checkpointName string) error {
	return r.db.Model(&entity.Checkpoint{}).
		Where(
			"checkpoint_name = ? AND status IN ?",
			checkpointName,
			[]string{
				entity.StatusPrepare,
				entity.StatusRunning,
			},
		).
		Update("status", entity.StatusFailed).Error
}

func (r *Repository) StartRestore(checkpointName string) error {
	result := r.db.Model(&entity.Checkpoint{}).
		Where(
			"checkpoint_name = ? AND status IN ?",
			checkpointName,
			[]string{
				entity.StatusFinish,
				entity.StatusRestored,
			},
		).
		Update("status", entity.StatusRestoring)

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("checkpoint is not available for restore")
	}

	return nil
}

func (r *Repository) FinishRestore(checkpointName string) error {
	result := r.db.Model(&entity.Checkpoint{}).
		Where(
			"checkpoint_name = ? AND status = ?",
			checkpointName,
			entity.StatusRestoring,
		).
		Update("status", entity.StatusRestored)

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("checkpoint is not in restoring state")
	}

	return nil
}

func (r *Repository) FailRestore(checkpointName string) error {
	result := r.db.Model(&entity.Checkpoint{}).
		Where(
			"checkpoint_name = ? AND status = ?",
			checkpointName,
			entity.StatusRestoring,
		).
		Update("status", entity.StatusRestoreFailed)

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return fmt.Errorf("checkpoint is not in restoring state")
	}

	return nil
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
				entity.StatusRestoring,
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
		query = query.Where(
			"created_at < ?",
			endDate.AddDate(0, 0, 1),
		)
	}

	err := query.
		Order("created_at DESC").
		Order("id DESC").
		Find(&checkpoints).Error

	return checkpoints, err
}

func (r *Repository) Delete(checkpointName string) error {
	result := r.db.
		Where(
			"checkpoint_name = ? AND status NOT IN ?",
			checkpointName,
			[]string{
				entity.StatusPrepare,
				entity.StatusRunning,
				entity.StatusRestoring,
			},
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

func (r *Repository) GetByName(
	checkpointName string,
) (*entity.Checkpoint, error) {
	var checkpoint entity.Checkpoint

	err := r.db.
		Where("checkpoint_name = ?", checkpointName).
		First(&checkpoint).Error

	if err != nil {
		return nil, err
	}

	return &checkpoint, nil
}

func (r *Repository) CancelRestore(checkpointName string) error {
	result := r.db.Model(&entity.Checkpoint{}).
		Where("checkpoint_name = ?", checkpointName).
		Update("status", entity.StatusFinish)

	if result.Error != nil {
		return result.Error
	}

	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}

	return nil
}
