package backup

import (
	"errors"
	"time"

	"github.com/tacenva/tacenva-core/entity"
	internalbackup "github.com/tacenva/tacenva-core/internal/backup"
	"github.com/tacenva/tacenva-core/snapshot"
	"gorm.io/gorm"
)

var (
	ErrForbidden             = errors.New("Only root group admins can perform this action")
	ErrBackupInProgress      = internalbackup.ErrBackupInProgress
	ErrRestoreNotPending     = internalbackup.ErrRestoreNotPending
	ErrRestoreAlreadyApplied = internalbackup.ErrRestoreAlreadyApplied
)

type Service struct {
	implementation *internalbackup.Service
	sotID          string
	Internal       *InternalService

	isRootGroup func(
		sotID string,
		groupID string,
	) (bool, error)
}

func NewService(
	repository *Repository,
	storageRootPath string,
	sotID string,
	coordinator *snapshot.Coordinator,

	isRootGroup func(
		sotID string,
		groupID string,
	) (bool, error),

) (*Service, error) {
	if repository == nil || repository.implementation == nil {
		return nil, gorm.ErrInvalidDB
	}

	implementation, err := internalbackup.NewService(
		repository.implementation,
		storageRootPath,
		sotID,
		coordinator,
	)
	if err != nil {
		return nil, err
	}

	return &Service{
		implementation: implementation,
		Internal: &InternalService{
			implementation: implementation,
		},
		sotID:       sotID,
		isRootGroup: isRootGroup,
	}, nil
}

func (s *Service) authorize(authorizer *entity.User) error {
	if !authorizer.HasAdminAccess() {
		return ErrForbidden
	}

	isRoot, err := s.isRootGroup(
		s.sotID,
		authorizer.AccessUnit.GroupID,
	)
	if err != nil {
		return err
	}

	if isRoot {
		return nil
	}
	return ErrForbidden
}

// Service
func (s *Service) Prepare(authorizer *entity.User) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.implementation.Prepare()
}

func (s *Service) StartBackup(authorizer *entity.User) (string, error) {
	if err := s.authorize(authorizer); err != nil {
		return "", err
	}

	return s.implementation.StartBackup()
}

func (s *Service) GetStatus(authorizer *entity.User) (string, error) {
	if err := s.authorize(authorizer); err != nil {
		return "", err
	}

	return s.implementation.GetStatus()
}

func (s *Service) List(
	authorizer *entity.User,
	startDate *time.Time,
	endDate *time.Time,
) ([]entity.Checkpoint, error) {
	if err := s.authorize(authorizer); err != nil {
		return nil, err
	}

	return s.implementation.List(startDate, endDate)
}

func (s *Service) DeleteCheckpoint(
	authorizer *entity.User,
	checkpointName string,
) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.implementation.DeleteCheckpoint(checkpointName)
}

func (s *Service) PrepareRestore(
	authorizer *entity.User,
	checkpointName string,
) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.implementation.PrepareRestore(checkpointName)
}

func (s *Service) StartRestore(authorizer *entity.User) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.implementation.StartRestore()
}

func (s *Service) CancelRestore(authorizer *entity.User) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.implementation.CancelRestore()
}
