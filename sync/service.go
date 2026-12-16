package sync

import (
	"errors"
	"fmt"
	"strings"

	"github.com/tacenva/tacenva-core/contract"
	"github.com/tacenva/tacenva-core/entity"
	"github.com/tacenva/tacenva-core/genericerror"
	"github.com/tacenva/tacenva-core/internal/user"
	"gorm.io/gorm"
)

const defaultSyncChangeLimit = 500

type Service struct {
	repository  *Repository
	userService *user.Service
}

func NewService(
	db *gorm.DB,
	userService *user.Service,
) *Service {
	return &Service{
		repository:  NewRepository(db),
		userService: userService,
	}
}

func (s *Service) RecordChange(
	tx *gorm.DB,
	syncChangeID *string,
	entityName string,
	entityID string,
	operation entity.SyncOperation,
	sotID string,
	changedBy string,
) error {
	entityName = strings.TrimSpace(entityName)
	entityID = strings.TrimSpace(entityID)
	sotID = strings.TrimSpace(sotID)
	if err := genericerror.ValidateRequired(map[string]any{
		"sync entity name": entityName,
		"sync entity id":   entityID,
		"sot id":           sotID,
		"sync transaction": tx,
	}); err != nil {
		return err
	}

	switch operation {
	case entity.OperationCreate,
		entity.OperationUpdate,
		entity.OperationDelete,
		entity.OperationChange:
	default:
		return fmt.Errorf("invalid sync operation %q", operation)
	}

	updateState := syncChangeID != nil && *syncChangeID != ""
	if updateState {
		exists, err := s.repository.SyncChangeExists(
			tx,
			*syncChangeID,
			sotID,
		)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf(
				"sync change %q not found for SoT %q",
				*syncChangeID,
				sotID,
			)
		}
	}

	change := entity.SyncChange{
		Entity:    entityName,
		EntityID:  entityID,
		Operation: operation,
		SotID:     sotID,
		ChangedBy: changedBy,
	}

	if err := s.repository.CreateSyncChange(tx, &change); err != nil {
		return err
	}

	if !updateState {
		return nil
	}

	state := s.repository.NewSyncState(
		sotID,
		entityName,
		change.ID,
	)

	if err := s.repository.UpsertSyncState(tx, &state); err != nil {
		return fmt.Errorf("update sync state: %w", err)
	}

	return nil
}

func (s *Service) getChangesAfter(
	sotID string,
	entityName string,
	changeMetadata *contract.ChangeMetadata,
) ([]entity.SyncChange, error) {
	if changeMetadata.Count <= 0 {
		return nil, nil
	}

	const maxLimit int64 = 1<<31 - 1

	limit := changeMetadata.Count
	if limit > maxLimit {
		limit = maxLimit
	}

	batch, err := s.repository.GetChangesAfter(
		sotID,
		entityName,
		changeMetadata.ChangeID,
		int(limit),
	)
	if err != nil {
		return nil, err
	}

	batchLen := int64(len(batch))

	if batchLen == 0 {
		return nil, nil
	}

	if batchLen >= changeMetadata.Count {
		return batch, nil
	}

	remaining, err := s.getChangesAfter(
		sotID,
		entityName,
		&contract.ChangeMetadata{
			Count:    changeMetadata.Count - batchLen,
			ChangeID: batch[len(batch)-1].ID,
		},
	)
	if err != nil {
		return nil, err
	}

	return append(batch, remaining...), nil
}

func (s *Service) GetChangesAfter(
	sotID string,
	entityName string,
	changeMetadata *contract.ChangeMetadata,
) ([]entity.SyncChange, error) {
	entityName = strings.TrimSpace(entityName)
	sotID = strings.TrimSpace(sotID)
	if err := genericerror.ValidateRequired(map[string]any{
		"sync entity name": entityName,
		"sot id":           sotID,
		"change metadata":  changeMetadata,
	}); err != nil {
		return nil, err
	}

	if changeMetadata.Count <= 0 {
		changeMetadata.Count = defaultSyncChangeLimit
	}

	return s.getChangesAfter(
		sotID,
		entityName,
		changeMetadata,
	)
}

func (s *Service) GetSyncState(
	sotID string,
	entityName string,
) (entity.SyncState, error) {
	entityName = strings.TrimSpace(entityName)
	sotID = strings.TrimSpace(sotID)
	if err := genericerror.ValidateRequired(map[string]any{
		"sync entity name": entityName,
		"sot id":           sotID,
	}); err != nil {
		return entity.SyncState{}, err
	}

	state, err := s.repository.GetSyncState(sotID, entityName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return entity.SyncState{}, nil
		}
		return entity.SyncState{}, fmt.Errorf("get sync state: %w", err)
	}

	return state, nil
}

func (s *Service) GetChangeCount(
	sotID string,
	entityName string,
	startID string,
) (int64, error) {
	entityName = strings.TrimSpace(entityName)
	sotID = strings.TrimSpace(sotID)
	if err := genericerror.ValidateRequired(map[string]any{
		"sync entity name": entityName,
		"sot id":           sotID,
	}); err != nil {
		return 0, err
	}

	// if startID == "" {
	// 	return 0, nil
	// }
	return s.repository.GetChangeCount(
		sotID,
		entityName,
		startID,
	)
}

func (s *Service) Transaction(
	fn func(tx *gorm.DB) error,
) error {
	return s.repository.Transaction(fn)
}

func (s *Service) InsertSyncChanges(
	tx *gorm.DB,
	sotID string,
	entityName string,
	changes []entity.SyncChange,
) error {
	entityName = strings.TrimSpace(entityName)
	sotID = strings.TrimSpace(sotID)
	if err := genericerror.ValidateRequired(map[string]any{
		"sync entity name": entityName,
		"sot id":           sotID,
		"sync transaction": tx,
	}); err != nil {
		return err
	}

	if len(changes) == 0 {
		return nil
	}

	for i := range changes {
		changes[i].SotID = sotID
	}

	if err := s.repository.CreateSyncChanges(tx, changes); err != nil {
		return err
	}

	return s.SetSyncStateToBeLatest(tx, sotID, entityName)
}

func (s *Service) SetSyncStateToBeLatest(
	tx *gorm.DB,
	sotID string,
	entityName string,
) error {
	entityName = strings.TrimSpace(entityName)
	sotID = strings.TrimSpace(sotID)
	if err := genericerror.ValidateRequired(map[string]any{
		"sync entity name": entityName,
		"sot id":           sotID,
		"sync transaction": tx,
	}); err != nil {
		return err
	}

	lastChange, err := s.repository.GetLatestSyncChange(
		tx,
		sotID,
		entityName,
	)
	if err != nil {
		return err
	}

	state := s.repository.NewSyncState(
		sotID,
		entityName,
		lastChange.ID,
	)

	if err := s.repository.UpsertSyncState(tx, &state); err != nil {
		return fmt.Errorf("update sync state: %w", err)
	}

	return nil
}

func (s *Service) GetLatestSyncChange(
	sotID string,
	entityName string,
) (*entity.SyncChange, error) {
	entityName = strings.TrimSpace(entityName)
	sotID = strings.TrimSpace(sotID)
	if err := genericerror.ValidateRequired(map[string]any{
		"sync entity name": entityName,
		"sot id":           sotID,
	}); err != nil {
		return nil, err
	}

	state, err := s.repository.GetSyncState(sotID, entityName)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}

		return nil, err
	}

	return s.repository.GetLatestSyncChangeByState(&state)
}

func (s *Service) DeleteByEntityPrefix(
	sotID string,
	prefix string,
) error {
	return s.repository.Transaction(func(tx *gorm.DB) error {
		entityNames, err := s.repository.GetUniqueEntitiesByPrefix(
			tx,
			sotID,
			prefix,
		)
		if err != nil {
			return err
		}

		if len(entityNames) == 0 {
			return nil
		}

		if err := s.repository.DeleteSyncStates(
			tx,
			sotID,
			entityNames,
		); err != nil {
			return err
		}

		if err := s.repository.DeleteSyncChanges(
			tx,
			sotID,
			entityNames,
		); err != nil {
			return err
		}

		return nil
	})
}
