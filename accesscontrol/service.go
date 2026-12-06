package accesscontrol

import (
	"errors"

	"github.com/tacenva/tacenva-core/contract"
	"github.com/tacenva/tacenva-core/entity"
	"github.com/tacenva/tacenva-core/genericerror"
	"github.com/tacenva/tacenva-core/internal/accessgroup"
	"github.com/tacenva/tacenva-core/internal/accessunit"
	"github.com/tacenva/tacenva-core/internal/user"
	"github.com/tacenva/tacenva-core/snapshot"
	"gorm.io/gorm"
)

type Service struct {
	userService        *user.Service
	accessunitService  *accessunit.Service
	accessgroupService *accessgroup.Service

	Internal *Internal

	transaction func(fn func(tx *gorm.DB) error) error
	coordinator *snapshot.Coordinator
}

func NewService(
	userService *user.Service,
	accessunitService *accessunit.Service,
	accessgroupService *accessgroup.Service,
	coordinator *snapshot.Coordinator,
	transaction func(fn func(tx *gorm.DB) error) error,
) *Service {
	return &Service{
		userService:        userService,
		accessunitService:  accessunitService,
		accessgroupService: accessgroupService,
		transaction:        transaction,
		coordinator:        coordinator,

		Internal: NewInternalService(
			userService,
			accessunitService,
			accessgroupService,
		),
	}
}

func (s *Service) CreateGroup(
	authorizer *entity.User,
	accessGroupReq *contract.AccessGroupSetupRequest,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := verifyAdminAccess(authorizer); err != nil {
		return err
	}

	if accessGroupReq == nil {
		return genericerror.ErrEmptyValue
	}
	if accessGroupReq.ParentGroupID == "" {
		return errors.New("No selected parent group")
	}

	return s.accessgroupService.CreateGroup(
		authorizer.AccessUnit.SotID,
		authorizer.AccessUnit.GroupID,
		authorizer.IdentityKey(),
		accessGroupReq,
	)
}

func (s *Service) UpdateGroup(
	authorizer *entity.User,
	accessGroup *entity.AccessGroup,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := s.verifyGroupAccess(
		authorizer,
		authorizer.AccessUnit.GroupID,
		accessGroup.ID,
		false,
	); err != nil {
		return err
	}

	return s.accessgroupService.UpdateGroup(
		authorizer.AccessUnit.SotID,
		authorizer.AccessUnit.GroupID,
		authorizer.IdentityKey(),
		accessGroup,
	)
}

func (s *Service) DeleteGroup(
	authorizer *entity.User,
	id string,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := s.verifyGroupAccess(
		authorizer,
		authorizer.AccessUnit.GroupID,
		id,
		true,
	); err != nil {
		return err
	}

	return s.accessgroupService.DeleteGroup(
		authorizer.AccessUnit.SotID,
		authorizer.AccessUnit.GroupID,
		authorizer.IdentityKey(),
		id,
	)
}

func (s *Service) GroupWithChildren(
	authorizer *entity.User,
	id string,
) ([]contract.AccessGroupTree, error) {
	if id == "" {
		id = authorizer.AccessUnit.GroupID
	}

	if err := s.verifyGroupAccess(
		authorizer,
		authorizer.AccessUnit.GroupID,
		id,
		false,
	); err != nil {
		return nil, err
	}

	return s.accessgroupService.GroupWithChildren(
		authorizer.AccessUnit.SotID,
		id,
	)
}

func (s *Service) List(
	sotID string,
) ([]entity.AccessGroup, error) {
	return s.accessgroupService.List(sotID)
}

func (s *Service) GetTree(
	groupID string,
	sotID string,
) ([]entity.AccessGroup, error) {
	return s.accessgroupService.GetTree(groupID, sotID)
}

func (s *Service) PublicKeyOfGroups(
	authorizer *entity.User,
	groupIDS []string,
) (map[string]string, error) {
	if err := verifyWriterAccess(authorizer); err != nil {
		return nil, err
	}

	return s.accessgroupService.PublicKeyList(
		authorizer.AccessUnit.SotID,
		groupIDS,
	)
}

func (s *Service) SyncGroups(
	sotID string,
	groups []entity.AccessGroup,
	lastSyncChange *entity.SyncChange,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	return s.accessgroupService.SyncGroups(
		sotID,
		groups,
		lastSyncChange,
	)
}

func (s *Service) CreateUnit(
	authorizer *entity.User,
	accessUnitReq *contract.AccessUnitSetupReq,
) (*entity.AccessUnit, error) {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if accessUnitReq == nil || accessUnitReq.AccessUnit == nil {
		return nil, genericerror.ErrEmptyValue
	}

	if err := s.verifyGroupAccess(
		authorizer,
		authorizer.AccessUnit.GroupID,
		accessUnitReq.AccessUnit.GroupID,
		false,
	); err != nil {
		return nil, err
	}

	if err := s.accessunitService.CreateUnit(
		authorizer.AccessUnit.SotID,
		accessUnitReq,
	); err != nil {
		return nil, err
	}

	return accessUnitReq.AccessUnit, nil
}

func (s *Service) UpdateUnit(
	authorizer *entity.User,
	accessUnit *entity.AccessUnit,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := s.verifyUnitAccess(
		authorizer,
		accessUnit.ID,
		false,
	); err != nil {
		return err
	}

	return s.accessunitService.UpdateUnit(
		authorizer.AccessUnit.SotID,
		accessUnit,
	)
}

func (s *Service) DeleteUnit(
	authorizer *entity.User,
	unitID string,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := s.verifyUnitAccess(
		authorizer,
		unitID,
		true,
	); err != nil {
		return err
	}

	return s.accessunitService.DeleteUnit(
		authorizer.AccessUnit.SotID,
		unitID,
	)
}

func (s *Service) SetRevokeUnit(
	authorizer *entity.User,
	unitID string,
	isRevoked bool,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := s.verifyUnitAccess(
		authorizer,
		unitID,
		true,
	); err != nil {
		return err
	}

	return s.accessunitService.SetRevokeUnit(
		authorizer.AccessUnit.SotID,
		unitID,
		isRevoked,
	)
}

func (s *Service) UnitList(
	authorizer *entity.User,
	groupID string,
) ([]contract.AccessUnitWithUserCount, error) {
	if err := verifyAdminAccess(authorizer); err != nil {
		return nil, err
	}

	return s.accessunitService.UnitsByGroup(
		authorizer.AccessUnit.SotID,
		groupID,
	)
}

func (s *Service) SetApprovalUser(
	authorizer *entity.User,
	userID string,
	isRevoked bool,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := s.verifyUserAccess(authorizer, userID); err != nil {
		return err
	}

	return s.accessunitService.SetApprovalUser(
		userID,
		isRevoked,
	)
}

func (s *Service) DeleteUser(
	authorizer *entity.User,
	userID string,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	if err := s.verifyUserAccess(authorizer, userID); err != nil {
		return err
	}

	return s.accessunitService.DeleteUser(userID)
}

func (s *Service) GetLastSyncChange(
	sotID string,
) (*entity.SyncChange, error) {
	return s.accessgroupService.GetLatestSyncChange(sotID)
}

func (s *Service) Destroy(
	sotID string,
) error {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	return s.transaction(func(tx *gorm.DB) error {
		if err := s.userService.Destroy(tx, sotID); err != nil {
			return err
		}

		if err := s.accessunitService.Destroy(tx, sotID); err != nil {
			return err
		}

		if err := s.accessgroupService.Destroy(tx, sotID); err != nil {
			return err
		}

		return nil
	})
}
