package app

import (
	"fmt"

	"github.com/tacenva/tacenva-core/accesscontrol"
	"github.com/tacenva/tacenva-core/auth"
	"github.com/tacenva/tacenva-core/backup"
	"github.com/tacenva/tacenva-core/config"
	"github.com/tacenva/tacenva-core/internal/accessgroup"
	"github.com/tacenva/tacenva-core/internal/accessunit"
	"github.com/tacenva/tacenva-core/internal/user"
	"github.com/tacenva/tacenva-core/snapshot"
	"github.com/tacenva/tacenva-core/sync"
	"gorm.io/gorm"
)

type Services struct {
	Auth          *auth.Service
	AccessControl *accesscontrol.Service
	SyncService   *sync.Service
	BackupService *backup.Service

	Coordinator *snapshot.Coordinator
}

func NewServices(
	appDB *gorm.DB,
	backupDB *gorm.DB,
	cfg *config.Config,
) (*Services, error) {
	userService := user.NewService(
		user.NewRepository(appDB),
	)

	syncService := sync.NewService(
		appDB,
		userService,
	)

	accessunitService := accessunit.NewService(
		accessunit.NewRepository(appDB),
	)

	accessgroupService := accessgroup.NewService(
		accessgroup.NewRepository(appDB),
		accessunitService.CreateUnitByTx,
		syncService,
	)

	coordinator := snapshot.NewCoordinator()
	accessControlService := accesscontrol.NewService(
		userService,
		accessunitService,
		accessgroupService,
		coordinator,
		func(fn func(tx *gorm.DB) error) error {
			return appDB.Transaction(fn)
		},
	)

	authService := auth.NewService(
		userService,
		accessunitService,
		accessgroupService,
		coordinator,
		cfg.Identity(),
	)

	backupRepository := backup.NewRepository(
		backupDB,
	)

	// Finish pending restore before recovering unfinished operations.
	if err := backup.FinishPendingRestore(
		backupRepository,
		cfg.BaseDir,
	); err != nil {
		return nil, fmt.Errorf(
			"finish pending restore: %w",
			err,
		)
	}

	backupService, err := backup.NewService(
		backupRepository,
		cfg.BaseDir,
		cfg.SotID,
		coordinator,
		accessgroupService.IsRootGroup,
	)
	if err != nil {
		return nil, err
	}

	return &Services{
		Auth:          authService,
		AccessControl: accessControlService,
		SyncService:   syncService,
		BackupService: backupService,
		Coordinator:   coordinator,
	}, nil
}
