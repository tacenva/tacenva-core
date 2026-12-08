package backup

import (
	internalbackup "github.com/tacenva/tacenva-core/internal/backup"
	"gorm.io/gorm"
)

type Internal struct {
	*internalbackup.Service
}

func NewRepository(db *gorm.DB) *internalbackup.Repository {
	return internalbackup.NewRepository(db)
}

// Restore lifecycle
func ApplyPendingRestore(rootPath string) error {
	return internalbackup.ApplyPendingRestore(rootPath)
}

func FinishPendingRestore(
	repository *internalbackup.Repository,
	rootPath string,
) error {
	if repository == nil {
		return gorm.ErrInvalidDB
	}

	return internalbackup.FinishPendingRestore(repository, rootPath)
}
