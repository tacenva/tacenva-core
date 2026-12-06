package backup

import (
	"time"

	"github.com/tacenva/tacenva-core/entity"
	internalbackup "github.com/tacenva/tacenva-core/internal/backup"
	"gorm.io/gorm"
)

type InternalService struct {
	implementation *internalbackup.Service
}

type Repository struct {
	implementation *internalbackup.Repository
}

func NewRepository(db *gorm.DB) *Repository {
	return &Repository{
		implementation: internalbackup.NewRepository(db),
	}
}

// Internal service
func (s *InternalService) Prepare() error {
	return s.implementation.Prepare()
}

func (s *InternalService) StartBackup() (string, error) {
	return s.implementation.StartBackup()
}

func (s *InternalService) GetStatus() (string, error) {
	return s.implementation.GetStatus()
}

func (s *InternalService) List(
	startDate *time.Time,
	endDate *time.Time,
) ([]entity.Checkpoint, error) {
	return s.implementation.List(startDate, endDate)
}

func (s *InternalService) DeleteCheckpoint(checkpointName string) error {
	return s.implementation.DeleteCheckpoint(checkpointName)
}

func (s *InternalService) PrepareRestore(checkpointName string) error {
	return s.implementation.PrepareRestore(checkpointName)
}

func (s *InternalService) StartRestore() error {
	return s.implementation.StartRestore()
}

func (s *InternalService) CancelRestore() error {
	return s.implementation.CancelRestore()
}

// Restore lifecycle
func ApplyPendingRestore(rootPath string) error {
	return internalbackup.ApplyPendingRestore(rootPath)
}

func FinishPendingRestore(
	repository *Repository,
	rootPath string,
) error {
	if repository == nil || repository.implementation == nil {
		return gorm.ErrInvalidDB
	}

	return internalbackup.FinishPendingRestore(repository.implementation, rootPath)
}
