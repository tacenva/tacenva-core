package auth

import (
	"github.com/tacenva/tacenva-core/contract"
	"github.com/tacenva/tacenva-core/entity"
	"github.com/tacenva/tacenva-core/genericerror"
	"github.com/tacenva/tacenva-core/internal/accessgroup"
	"github.com/tacenva/tacenva-core/internal/accessunit"
	"github.com/tacenva/tacenva-core/internal/user"
	"github.com/tacenva/tacenva-core/snapshot"
)

type Service struct {
	userService        *user.Service
	accessunitService  *accessunit.Service
	accessgroupService *accessgroup.Service
	sotIdentity        string
	coordinator        *snapshot.Coordinator
}

func NewService(
	userService *user.Service,
	accessunitService *accessunit.Service,
	accessgroupService *accessgroup.Service,
	coordinator *snapshot.Coordinator,
	sotIdentity string,
) *Service {
	return &Service{
		userService:        userService,
		accessunitService:  accessunitService,
		accessgroupService: accessgroupService,
		sotIdentity:        sotIdentity,
		coordinator:        coordinator,
	}
}

func (s *Service) Enroll(
	enrollRequest *contract.EnrollRequest,
	sotID string,
	userStatus entity.UserStatus,
) (*contract.EnrollResponse, error) {
	s.coordinator.BeginWrite()
	defer s.coordinator.EndWrite()

	accessUnit, err := s.accessunitService.GetUnitByPublicKey(
		sotID,
		enrollRequest.PublicKey,
	)
	if err != nil {
		return nil, err
	}

	if userStatus == entity.UserStatusPending && accessUnit.AutoApprove {
		userStatus = entity.UserStatusApproved
	}

	user, token, err := s.userService.Create(
		enrollRequest.ReplicaIdentity,
		accessUnit.ID,
		userStatus,
	)
	if err != nil {
		return nil, err
	}

	response := contract.EnrollResponse{
		SotIdentity: s.sotIdentity,
		Status:      userStatus,
		AuthToken:   token,
		AccessLevel: accessUnit.Level,
	}

	if userStatus == entity.UserStatusApproved {
		var (
			groups         []entity.AccessGroup
			lastSyncChange *entity.SyncChange
		)

		if accessUnit.Level.AllowsWrite() {
			groups, err = s.accessgroupService.GetTree(
				user.AccessUnit.GroupID,
				sotID,
			)
			if err != nil {
				return nil, err
			}

			lastSyncChange, err = s.accessgroupService.GetLatestSyncChange(sotID)
			if err != nil {
				return nil, err
			}
		}

		groupKeyData, err := s.accessunitService.GetGroupKeyByUserID(user.ID)
		if err != nil {
			return nil, err
		}

		response.GroupAssignment = &contract.GroupAssignment{
			ID:             user.AccessUnit.GroupID,
			LastSyncChange: lastSyncChange,
			GroupKeyData:   *groupKeyData,
			Items:          groups,
		}
	}

	return &response, nil
}

func (s *Service) GetUserData(token string) (*entity.User, error) {
	userData, err := s.userService.GetByToken(token)
	if err != nil {
		return nil, err
	}

	if !userData.AccessUnit.IsAllowed() {
		return nil, genericerror.ErrAccessRevoked
	}

	switch userData.Status {
	case entity.UserStatusApproved:
		return userData, nil

	case entity.UserStatusPending:
		return nil, genericerror.ErrAccessPending

	case entity.UserStatusRevoked:
		return nil, genericerror.ErrAccessRevoked

	default:
		return nil, user.ErrStatusInvalid
	}
}

func (s *Service) GetAuthDataWithGroupList(
	authorizedUser *entity.User,
	sotID string,
	accessGroupLastChangeID string,
) (*contract.AuthDataResp, error) {
	authData := contract.AuthDataResp{
		Status:      authorizedUser.Status,
		AccessLevel: authorizedUser.AccessUnit.Level,
	}

	if authorizedUser.AccessUnit.Revoked {
		authData.Status = entity.UserStatusRevoked
	}

	var (
		groups         []entity.AccessGroup
		lastSyncChange *entity.SyncChange
	)

	if authorizedUser.HasWriteAccess() {
		var err error
		groups, err = s.accessgroupService.GetTree(
			authorizedUser.AccessUnit.GroupID,
			sotID,
		)
		if err != nil {
			return nil, err
		}

		lastSyncChange, err = s.accessgroupService.GetLatestSyncChange(sotID)
		if err != nil {
			return nil, err
		}
	}

	groupKeyData, err := s.accessunitService.GetGroupKeyByUserID(
		authorizedUser.ID,
	)
	if err != nil {
		return nil, err
	}

	authData.GroupAssignment = &contract.GroupAssignment{
		ID:             authorizedUser.AccessUnit.GroupID,
		LastSyncChange: lastSyncChange,
		GroupKeyData:   *groupKeyData,
		Items:          groups,
	}

	return &authData, nil
}
