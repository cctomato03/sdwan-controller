package service

// 本文件覆盖 WS4-4b 多级控制器的两个管理对象：
//
//   - sdwan_region：区域树（Level 1=总部，2=区域，3=边缘），父子关系严格按
//     层级逐级下挂，因此「parent.Level == level-1」这一条规则天然杜绝环；
//   - sdwan_controller_peer：区域下的控制器对等体（parent/peer/child），
//     记录同步版本与最近同步时间，同步令牌以 PKI 密钥环加密后落库且永不回显。
//
// 与 PID 类似，区域编码是全局唯一索引（不按租户复合），因此预查必须带
// Unscoped()：软删除的行仍然占用唯一索引，否则会出现「校验通过但插入失败」。
//
// 区域/对等体的写入不参与策略编译，因此本文件不调用 reloadSDWANPolicy。

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

const (
	sdwanRegionLevelMin = 1
	sdwanRegionLevelMax = 3

	sdwanControllerPeerRoleDefault = "peer"
)

var sdwanControllerPeerRoles = map[string]struct{}{
	"parent": {},
	"peer":   {},
	"child":  {},
}

// ---------------------------------------------------------------------------
// 请求 / 查询结构
// ---------------------------------------------------------------------------

// SDWANRegionReq 区域创建/更新请求。
//
// 更新时 Level=0 表示沿用原层级，Code 为空表示沿用原编码；
// ParentID 始终按请求值处理（0 表示无上级）。
type SDWANRegionReq struct {
	ParentID   uint64 `json:"parentId,string"`
	Name       string `json:"name" binding:"required,max=128"`
	Code       string `json:"code" binding:"required,max=64"`
	Level      int    `json:"level" binding:"required,min=1,max=3"`
	PublicURL  string `json:"publicUrl" binding:"max=255"`
	Controller string `json:"controller" binding:"max=255"`
	Status     int    `json:"status"`
	Remark     string `json:"remark"`
}

// SDWANRegionQuery 区域列表查询条件。
//
// Level/ParentID/Status 用指针区分「未传」与「传 0」：状态 0 是合法的
// 「停用」，用 int 会把「未传」误当成「只看停用」（sdwan_network 的旧问题）。
type SDWANRegionQuery struct {
	Keyword  string  `form:"keyword"`
	Level    *int    `form:"level"`
	ParentID *uint64 `form:"parentId"`
	Status   *int    `form:"status"`
	Page     int     `form:"page"`
	PageSize int     `form:"pageSize"`
}

// SDWANControllerPeerReq 控制器对等体创建/更新请求。
//
// SyncToken 为空时：创建即不设置令牌，更新则保持原令牌不变。
type SDWANControllerPeerReq struct {
	RegionID  uint64 `json:"regionId,string" binding:"required"`
	Name      string `json:"name" binding:"max=128"`
	URL       string `json:"url" binding:"required,max=255"`
	Role      string `json:"role"`
	Status    int    `json:"status"`
	SyncToken string `json:"syncToken" binding:"max=256"`
	Remark    string `json:"remark"`
}

// SDWANControllerPeerQuery 控制器对等体列表查询条件。
type SDWANControllerPeerQuery struct {
	RegionID uint64 `form:"regionId"`
	Role     string `form:"role"`
	Keyword  string `form:"keyword"`
	Status   *int   `form:"status"`
	Page     int    `form:"page"`
	PageSize int    `form:"pageSize"`
}

// SDWANControllerPeerSyncReq 同步进度上报请求。
type SDWANControllerPeerSyncReq struct {
	Version int64 `json:"version"`
}

// ---------------------------------------------------------------------------
// 区域
// ---------------------------------------------------------------------------

// ListSDWANRegions 按租户列出区域。
func (s *Service) ListSDWANRegions(ctx context.Context, q *SDWANRegionQuery, p *principal.Info) ([]entity.SDWANRegion, int64, error) {
	if q == nil {
		q = &SDWANRegionQuery{}
	}
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)

	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANRegion{}).
		Where("tenant_id = ?", sdwanTenantID(p))
	if keyword := strings.TrimSpace(q.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("(name LIKE ? OR code LIKE ?)", like, like)
	}
	if q.Level != nil {
		if err := normalizeSDWANRegionLevel(*q.Level); err != nil {
			return nil, 0, err
		}
		tx = tx.Where("level = ?", *q.Level)
	}
	if q.ParentID != nil {
		tx = tx.Where("parent_id = ?", *q.ParentID)
	}
	if q.Status != nil {
		if err := validateSDWANStatus(*q.Status); err != nil {
			return nil, 0, err
		}
		tx = tx.Where("status = ?", *q.Status)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANRegion, 0, pageSize)
	err := tx.Order("id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error
	if err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// CreateSDWANRegion 创建区域。
func (s *Service) CreateSDWANRegion(ctx context.Context, req *SDWANRegionReq, p *principal.Info) (*entity.SDWANRegion, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errs.Invalid("区域名称不能为空")
	}
	if len(name) > 128 {
		return nil, errs.Invalid("区域名称长度不能超过 128")
	}
	code := strings.TrimSpace(req.Code)
	if !sdwanCodePattern.MatchString(code) {
		return nil, errs.Invalid("区域编码格式不正确：需以小写字母开头，仅含小写字母、数字和连字符，长度 2-63")
	}
	level := req.Level
	if err := normalizeSDWANRegionLevel(level); err != nil {
		return nil, err
	}
	if err := validateSDWANStatus(req.Status); err != nil {
		return nil, err
	}
	parentID := req.ParentID
	if err := s.validateSDWANRegionParent(ctx, tenantID, parentID, level, 0); err != nil {
		return nil, err
	}
	publicURL, err := normalizeSDWANEndpointURL(req.PublicURL, "区域公开地址")
	if err != nil {
		return nil, err
	}
	controller := strings.TrimSpace(req.Controller)
	if len(controller) > 255 {
		return nil, errs.Invalid("区域控制器标识长度不能超过 255")
	}
	if taken, err := s.sdwanRegionCodeTaken(ctx, code, 0); err != nil {
		return nil, errs.ErrDB.WithErr(err)
	} else if taken {
		return nil, errs.Invalid("区域编码已被占用：区域编码全局唯一（含已删除区域）")
	}

	now := time.Now().UTC()
	region := &entity.SDWANRegion{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
			Remark:     strings.TrimSpace(req.Remark),
		},
		ParentID:   parentID,
		Name:       name,
		Code:       code,
		Level:      level,
		PublicURL:  publicURL,
		Controller: controller,
		Status:     req.Status,
		TenantID:   tenantID,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(region).Error; err != nil {
		if isSDWANDuplicateErr(err) {
			return nil, errs.Invalid("区域编码已被占用：区域编码全局唯一（含已删除区域）")
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return region, nil
}

// GetSDWANRegion 查询单个区域（租户内）。
func (s *Service) GetSDWANRegion(ctx context.Context, regionID uint64, p *principal.Info) (*entity.SDWANRegion, error) {
	return s.loadSDWANRegion(ctx, sdwanTenantID(p), regionID)
}

// UpdateSDWANRegion 更新区域。
//
// 层级变更需要同时满足两件事：新层级与上级区域匹配（validateSDWANRegionParent），
// 以及所有直接子区域仍然是「新层级+1」；否则层级树出现断裂，必须先调整子区域。
func (s *Service) UpdateSDWANRegion(ctx context.Context, regionID uint64, req *SDWANRegionReq, p *principal.Info) (*entity.SDWANRegion, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	region, err := s.loadSDWANRegion(ctx, tenantID, regionID)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errs.Invalid("区域名称不能为空")
	}
	if len(name) > 128 {
		return nil, errs.Invalid("区域名称长度不能超过 128")
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		code = region.Code
	} else if !sdwanCodePattern.MatchString(code) {
		return nil, errs.Invalid("区域编码格式不正确：需以小写字母开头，仅含小写字母、数字和连字符，长度 2-63")
	}
	level := req.Level
	if level == 0 {
		level = region.Level
	}
	if err := normalizeSDWANRegionLevel(level); err != nil {
		return nil, err
	}
	if err := validateSDWANStatus(req.Status); err != nil {
		return nil, err
	}
	if err := s.validateSDWANRegionParent(ctx, tenantID, req.ParentID, level, region.ID); err != nil {
		return nil, err
	}
	if level != region.Level {
		broken, err := sdwanTableHas(ctx, s.Repo.DB, &entity.SDWANRegion{},
			"tenant_id = ? AND parent_id = ? AND level <> ?", tenantID, region.ID, level+1)
		if err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
		if broken {
			return nil, errs.Invalid("修改层级会破坏子区域的层级关系，请先调整子区域")
		}
	}
	if taken, err := s.sdwanRegionCodeTaken(ctx, code, region.ID); err != nil {
		return nil, errs.ErrDB.WithErr(err)
	} else if taken {
		return nil, errs.Invalid("区域编码已被占用：区域编码全局唯一（含已删除区域）")
	}
	publicURL, err := normalizeSDWANEndpointURL(req.PublicURL, "区域公开地址")
	if err != nil {
		return nil, err
	}
	controller := strings.TrimSpace(req.Controller)
	if len(controller) > 255 {
		return nil, errs.Invalid("区域控制器标识长度不能超过 255")
	}

	now := time.Now().UTC()
	updates := map[string]any{
		"parent_id":   req.ParentID,
		"name":        name,
		"code":        code,
		"level":       level,
		"public_url":  publicURL,
		"controller":  controller,
		"status":      req.Status,
		"remark":      strings.TrimSpace(req.Remark),
		"update_by":   userID,
		"update_time": now,
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANRegion{}).
		Where("id = ? AND tenant_id = ?", region.ID, tenantID).
		Updates(updates)
	if res.Error != nil {
		if isSDWANDuplicateErr(res.Error) {
			return nil, errs.Invalid("区域编码已被占用：区域编码全局唯一（含已删除区域）")
		}
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrRegionNotFound
	}
	return s.loadSDWANRegion(ctx, tenantID, region.ID)
}

// DeleteSDWANRegion 删除区域（软删除）。
//
// 删除保护：存在子区域、控制器对等体，或该区域仍持有未过期的领导租约时拒绝，
// 避免留下悬空的层级树或仍在被写入的区域。区域删除时一并硬删除其租约行，
// 释放 region_id 唯一索引，避免重新创建时的历史残留。
func (s *Service) DeleteSDWANRegion(ctx context.Context, regionID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var region entity.SDWANRegion
		if err := tx.Where("tenant_id = ? AND id = ?", tenantID, regionID).Take(&region).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrRegionNotFound
			}
			return errs.ErrDB.WithErr(err)
		}

		hasChild, err := sdwanTableHas(ctx, tx, &entity.SDWANRegion{},
			"tenant_id = ? AND parent_id = ?", tenantID, regionID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if hasChild {
			return errs.Invalid("请先删除该区域下的子区域")
		}
		hasPeer, err := sdwanTableHas(ctx, tx, &entity.SDWANControllerPeer{},
			"tenant_id = ? AND region_id = ?", tenantID, regionID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if hasPeer {
			return errs.Invalid("请先删除该区域下的控制器对等体")
		}
		now := time.Now().UTC()
		activeLease, err := sdwanTableHas(ctx, tx, &entity.SDWANHALease{},
			"region_id = ? AND status = ? AND expires_at > ?", regionID, sdwanHALeaseStatusActive, now)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if activeLease {
			return errs.Invalid("该区域仍持有有效的领导租约，请先释放")
		}
		if err := tx.Unscoped().Where("region_id = ?", regionID).
			Delete(&entity.SDWANHALease{}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		res := tx.Model(&entity.SDWANRegion{}).
			Where("id = ? AND tenant_id = ?", regionID, tenantID).
			Updates(map[string]any{
				"deleted":     now.UnixMilli(),
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrRegionNotFound
		}
		return nil
	})
	if err != nil {
		var appErr *errs.AppError
		if errors.As(err, &appErr) {
			return appErr
		}
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 控制器对等体
// ---------------------------------------------------------------------------

// ListSDWANControllerPeers 按租户列出控制器对等体。
func (s *Service) ListSDWANControllerPeers(ctx context.Context, q *SDWANControllerPeerQuery, p *principal.Info) ([]entity.SDWANControllerPeer, int64, error) {
	if q == nil {
		q = &SDWANControllerPeerQuery{}
	}
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)

	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANControllerPeer{}).
		Where("tenant_id = ?", sdwanTenantID(p))
	if q.RegionID > 0 {
		tx = tx.Where("region_id = ?", q.RegionID)
	}
	if keyword := strings.TrimSpace(q.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("(name LIKE ? OR url LIKE ?)", like, like)
	}
	if role := strings.TrimSpace(q.Role); role != "" {
		normalized, err := normalizeSDWANControllerPeerRole(role)
		if err != nil {
			return nil, 0, err
		}
		tx = tx.Where("role = ?", normalized)
	}
	if q.Status != nil {
		if err := validateSDWANStatus(*q.Status); err != nil {
			return nil, 0, err
		}
		tx = tx.Where("status = ?", *q.Status)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANControllerPeer, 0, pageSize)
	err := tx.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error
	if err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// CreateSDWANControllerPeer 创建控制器对等体。SyncToken 非空时加密落库，永不回显。
func (s *Service) CreateSDWANControllerPeer(ctx context.Context, req *SDWANControllerPeerReq, p *principal.Info) (*entity.SDWANControllerPeer, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	if _, err := s.loadSDWANRegionForPeer(ctx, tenantID, req.RegionID); err != nil {
		return nil, err
	}
	url, err := normalizeSDWANEndpointURL(req.URL, "控制器地址")
	if err != nil {
		return nil, err
	}
	if url == "" {
		return nil, errs.Invalid("控制器地址不能为空")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = url
	}
	if len(name) > 128 {
		return nil, errs.Invalid("控制器对等体名称长度不能超过 128")
	}
	role, err := normalizeSDWANControllerPeerRole(req.Role)
	if err != nil {
		return nil, err
	}
	if err := validateSDWANStatus(req.Status); err != nil {
		return nil, err
	}
	tokenEnc, err := s.sealSDWANControllerPeerToken(req.SyncToken)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	peer := &entity.SDWANControllerPeer{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
			Remark:     strings.TrimSpace(req.Remark),
		},
		RegionID:     req.RegionID,
		Name:         name,
		URL:          url,
		Role:         role,
		Status:       req.Status,
		SyncTokenEnc: tokenEnc,
		TenantID:     tenantID,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(peer).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return peer, nil
}

// GetSDWANControllerPeer 查询单个控制器对等体（租户内）。返回对象已脱敏
// （SyncTokenEnc 为 json:"-"，不会出现在接口响应中）。
func (s *Service) GetSDWANControllerPeer(ctx context.Context, peerID uint64, p *principal.Info) (*entity.SDWANControllerPeer, error) {
	return s.loadSDWANControllerPeer(ctx, sdwanTenantID(p), peerID)
}

// UpdateSDWANControllerPeer 更新控制器对等体。SyncToken 为空时保留原令牌。
func (s *Service) UpdateSDWANControllerPeer(ctx context.Context, peerID uint64, req *SDWANControllerPeerReq, p *principal.Info) (*entity.SDWANControllerPeer, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	peer, err := s.loadSDWANControllerPeer(ctx, tenantID, peerID)
	if err != nil {
		return nil, err
	}
	if _, err := s.loadSDWANRegionForPeer(ctx, tenantID, req.RegionID); err != nil {
		return nil, err
	}
	url, err := normalizeSDWANEndpointURL(req.URL, "控制器地址")
	if err != nil {
		return nil, err
	}
	if url == "" {
		return nil, errs.Invalid("控制器地址不能为空")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = url
	}
	if len(name) > 128 {
		return nil, errs.Invalid("控制器对等体名称长度不能超过 128")
	}
	role, err := normalizeSDWANControllerPeerRole(req.Role)
	if err != nil {
		return nil, err
	}
	if err := validateSDWANStatus(req.Status); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	updates := map[string]any{
		"region_id":   req.RegionID,
		"name":        name,
		"url":         url,
		"role":        role,
		"status":      req.Status,
		"remark":      strings.TrimSpace(req.Remark),
		"update_by":   userID,
		"update_time": now,
	}
	if token := strings.TrimSpace(req.SyncToken); token != "" {
		enc, err := s.sealSDWANControllerPeerToken(token)
		if err != nil {
			return nil, err
		}
		updates["sync_token_enc"] = enc
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANControllerPeer{}).
		Where("id = ? AND tenant_id = ?", peer.ID, tenantID).
		Updates(updates)
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrControllerPeerNotFound
	}
	return s.loadSDWANControllerPeer(ctx, tenantID, peer.ID)
}

// DeleteSDWANControllerPeer 软删除控制器对等体。
func (s *Service) DeleteSDWANControllerPeer(ctx context.Context, peerID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	now := time.Now().UTC()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANControllerPeer{}).
		Where("id = ? AND tenant_id = ?", peerID, tenantID).
		Updates(map[string]any{
			"deleted":     now.UnixMilli(),
			"update_by":   userID,
			"update_time": now,
		})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrControllerPeerNotFound
	}
	return nil
}

// RecordSDWANControllerPeerSync 记录一次同步进度（last_version / last_sync_at）。
//
// 版本号不允许回退：回退意味着对端数据比本地旧，继续接受会让主控覆盖新配置。
func (s *Service) RecordSDWANControllerPeerSync(ctx context.Context, peerID uint64, version int64, p *principal.Info) (*entity.SDWANControllerPeer, error) {
	if version < 0 {
		return nil, errs.Invalid("同步版本号不能为负数")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	peer, err := s.loadSDWANControllerPeer(ctx, tenantID, peerID)
	if err != nil {
		return nil, err
	}
	if version < peer.LastVersion {
		return nil, errs.Invalid("同步版本号不能回退：当前版本 " + sdwanInt64String(peer.LastVersion))
	}

	now := time.Now().UTC()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANControllerPeer{}).
		Where("id = ? AND tenant_id = ?", peer.ID, tenantID).
		Updates(map[string]any{
			"last_version": version,
			"last_sync_at": now,
			"update_by":    userID,
			"update_time":  now,
		})
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrControllerPeerNotFound
	}
	return s.loadSDWANControllerPeer(ctx, tenantID, peer.ID)
}

// ---------------------------------------------------------------------------
// 内部辅助
// ---------------------------------------------------------------------------

// loadSDWANControllerPeer 按租户加载控制器对等体；不存在与越权都返回
// ErrControllerPeerNotFound（不泄露其他租户的资源是否存在）。
func (s *Service) loadSDWANControllerPeer(ctx context.Context, tenantID, peerID uint64) (*entity.SDWANControllerPeer, error) {
	if peerID == 0 {
		return nil, errs.ErrControllerPeerNotFound
	}
	var peer entity.SDWANControllerPeer
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", tenantID, peerID).
		Take(&peer).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrControllerPeerNotFound
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return &peer, nil
}

// loadSDWANRegionForPeer 校验对等体所属区域存在且同租户，统一返回可读的
// 参数错误，避免把 ErrRegionNotFound 直接抛给对等体创建/更新接口。
func (s *Service) loadSDWANRegionForPeer(ctx context.Context, tenantID, regionID uint64) (*entity.SDWANRegion, error) {
	region, err := s.loadSDWANRegion(ctx, tenantID, regionID)
	if err != nil {
		var appErr *errs.AppError
		if errors.As(err, &appErr) && appErr.Code == errs.ErrRegionNotFound.Code {
			return nil, errs.Invalid("区域不存在或不属于当前租户")
		}
		return nil, err
	}
	return region, nil
}

// sdwanRegionCodeTaken 预查区域编码占用情况。
//
// 使用 Unscoped：唯一索引不区分软删除，已删除行仍会阻断插入，预查必须与其一致，
// 否则用户看到的是「校验通过但保存失败」。excludeID 用于更新时排除自身。
func (s *Service) sdwanRegionCodeTaken(ctx context.Context, code string, excludeID uint64) (bool, error) {
	q := s.Repo.DB.WithContext(ctx).Unscoped().Model(&entity.SDWANRegion{}).Where("code = ?", code)
	if excludeID != 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// validateSDWANRegionParent 校验区域父子关系：
//   - 层级 1（总部）不能有上级；
//   - 层级 2/3 必须有上级，且上级同租户、层级恰好为当前层级减一；
//   - 上级不能是自身。
//
// 「层级严格递减」既保证树的形态，也天然排除了环。
func (s *Service) validateSDWANRegionParent(ctx context.Context, tenantID, parentID uint64, level int, selfID uint64) error {
	if level == sdwanRegionLevelMin {
		if parentID != 0 {
			return errs.Invalid("总部区域（层级 1）不能指定上级区域")
		}
		return nil
	}
	if parentID == 0 {
		return errs.Invalid("层级 2/3 的区域必须指定上级区域")
	}
	if selfID != 0 && parentID == selfID {
		return errs.Invalid("上级区域不能是自身")
	}
	parent, err := s.loadSDWANRegion(ctx, tenantID, parentID)
	if err != nil {
		var appErr *errs.AppError
		if errors.As(err, &appErr) && appErr.Code == errs.ErrRegionNotFound.Code {
			return errs.Invalid("上级区域不存在或不属于当前租户")
		}
		return err
	}
	if parent.Level != level-1 {
		return errs.Invalid("上级区域层级必须为当前层级减一")
	}
	return nil
}

// normalizeSDWANRegionLevel 校验区域层级取值。
func normalizeSDWANRegionLevel(level int) error {
	if level < sdwanRegionLevelMin || level > sdwanRegionLevelMax {
		return errs.Invalid("区域层级仅支持 1（总部）、2（区域）、3（边缘）")
	}
	return nil
}

// normalizeSDWANControllerPeerRole 校验并归一化对等体角色，空值默认 peer。
func normalizeSDWANControllerPeerRole(role string) (string, error) {
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		return sdwanControllerPeerRoleDefault, nil
	}
	if _, ok := sdwanControllerPeerRoles[role]; !ok {
		return "", errs.Invalid("控制器对等体角色仅支持 parent、peer 或 child")
	}
	return role, nil
}

// normalizeSDWANEndpointURL 校验并归一化 HTTP(S) 地址。
// 空值在区域场景下合法（不对外暴露公开地址），由调用方按需拒绝空值。
func normalizeSDWANEndpointURL(raw, field string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 255 {
		return "", errs.Invalid(field + "长度不能超过 255")
	}
	if raw == "" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		return "", errs.Invalid(field + "必须以 http:// 或 https:// 开头")
	}
	return raw, nil
}

// sealSDWANControllerPeerToken 用 PKI 密钥环加密同步令牌。
// 空令牌返回空串（不加密空值），未注入密钥环时明确报运行时未初始化。
func (s *Service) sealSDWANControllerPeerToken(token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", nil
	}
	if len(token) > 256 {
		return "", errs.Invalid("同步令牌长度不能超过 256")
	}
	if s.PKIKeyring == nil {
		return "", sdwanRuntimeErr("PKI 密钥环")
	}
	enc, err := s.PKIKeyring.Seal([]byte(token))
	if err != nil {
		return "", errs.ErrInternal.WithErr(err)
	}
	return enc, nil
}

// sdwanInt64String 轻量整数转字符串，避免为一个错误文案引入额外依赖。
func sdwanInt64String(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
