package backup

import (
	"errors"
	"time"

	"github.com/tacenva/tacenva-core/config"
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
	*Internal

	cfg         *config.Config
	isRootGroup func(
		sotID string,
		groupID string,
	) (bool, error)
}

func NewService(
	repository *internalbackup.Repository,
	cfg *config.Config,
	coordinator *snapshot.Coordinator,
	isRootGroup func(
		sotID string,
		groupID string,
	) (bool, error),
) (*Service, error) {
	if repository == nil {
		return nil, gorm.ErrInvalidDB
	}

	implementation, err := internalbackup.NewService(
		repository,
		cfg,
		coordinator,
	)
	if err != nil {
		return nil, err
	}

	return &Service{
		Internal: &Internal{
			Service: implementation,
		},
		cfg:         cfg,
		isRootGroup: isRootGroup,
	}, nil
}

func (s *Service) authorize(authorizer *entity.User) error {
	if authorizer == nil || !authorizer.HasAdminAccess() {
		return ErrForbidden
	}

	isRoot, err := s.isRootGroup(
		s.cfg.SotID,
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

	return s.Internal.Prepare()
}

func (s *Service) StartBackup(authorizer *entity.User) (string, error) {
	if err := s.authorize(authorizer); err != nil {
		return "", err
	}

	return s.Internal.StartBackup()
}

func (s *Service) GetStatus(authorizer *entity.User) (string, error) {
	if err := s.authorize(authorizer); err != nil {
		return "", err
	}

	return s.Internal.GetStatus()
}

func (s *Service) List(
	authorizer *entity.User,
	startDate *time.Time,
	endDate *time.Time,
) ([]entity.Checkpoint, error) {
	if err := s.authorize(authorizer); err != nil {
		return nil, err
	}

	return s.Internal.List(startDate, endDate)
}

func (s *Service) DeleteCheckpoint(
	authorizer *entity.User,
	checkpointName string,
) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.Internal.DeleteCheckpoint(checkpointName)
}

func (s *Service) PrepareRestore(
	authorizer *entity.User,
	checkpointName string,
) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.Internal.PrepareRestore(checkpointName)
}

func (s *Service) StartRestore(authorizer *entity.User) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.Internal.StartRestore()
}

func (s *Service) CancelRestore(authorizer *entity.User) error {
	if err := s.authorize(authorizer); err != nil {
		return err
	}

	return s.Internal.CancelRestore()
}
