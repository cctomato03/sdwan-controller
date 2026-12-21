package service

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// ---------------------------------------------------------------------------
// 项目档案
//
// 设备出库/预留时归属到项目。项目档案独立管理（编码/名称/客户/负责人/工期），
// 库存设备与流水同时保存 project（名称快照）与 project_id（关联），
// 项目改名不影响历史流水文字，但可按 ID 聚合统计。
// ---------------------------------------------------------------------------

// SDWANProjectReq 项目新增/编辑入参。
type SDWANProjectReq struct {
	Code        string     `json:"code" binding:"required,max=64"`
	Name        string     `json:"name" binding:"required,max=128"`
	Customer    string     `json:"customer" binding:"max=128"`
	Owner       string     `json:"owner" binding:"max=64"`
	Contact     string     `json:"contact" binding:"max=128"`
	Phone       string     `json:"phone" binding:"max=32"`
	Location    string     `json:"location" binding:"max=255"`
	Description string     `json:"description" binding:"max=512"`
	Status      *int       `json:"status"`
	StartedAt   *time.Time `json:"startedAt"`
	EndedAt     *time.Time `json:"endedAt"`
}

// SDWANProjectStat 项目设备统计。
type SDWANProjectStat struct {
	Total    int64 `json:"total"`
	InStock  int64 `json:"inStock"`
	Reserved int64 `json:"reserved"`
	Shipped  int64 `json:"shipped"`
	Deployed int64 `json:"deployed"`
	Returned int64 `json:"returned"`
	Scrapped int64 `json:"scrapped"`
}

// SDWANProjectView 项目列表项（含设备统计）。
type SDWANProjectView struct {
	entity.SDWANProject
	Stat SDWANProjectStat `json:"stat"`
}

// ListSDWANProjects 项目列表（支持关键字、状态筛选，带设备数统计）。
func (s *Service) ListSDWANProjects(ctx context.Context, p *principal.Info, keyword string, status *int, onlyEnabled bool) ([]SDWANProjectView, error) {
	tenantID := sdwanTenantID(p)
	q := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANProject{}).Where("tenant_id = ?", tenantID)
	if kw := strings.TrimSpace(keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("code LIKE ? OR name LIKE ? OR customer LIKE ? OR owner LIKE ?", like, like, like, like)
	}
	if status != nil {
		q = q.Where("status = ?", *status)
	} else if onlyEnabled {
		q = q.Where("status = ?", 1)
	}
	var rows []entity.SDWANProject
	if err := q.Order("status DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	out := make([]SDWANProjectView, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	// 一次查询统计所有项目的设备分布，避免 N+1
	ids := make([]uint64, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	type countRow struct {
		ProjectID uint64
		Status    string
		Count     int64
	}
	var counts []countRow
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
		Select("project_id, status, COUNT(*) AS count").
		Where("tenant_id = ? AND project_id IN ? AND deleted = 0", tenantID, ids).
		Group("project_id, status").Scan(&counts).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	statMap := make(map[uint64]*SDWANProjectStat, len(rows))
	for i := range rows {
		statMap[rows[i].ID] = &SDWANProjectStat{}
	}
	for _, c := range counts {
		st := statMap[c.ProjectID]
		if st == nil {
			continue
		}
		st.Total += c.Count
		switch c.Status {
		case "in_stock":
			st.InStock += c.Count
		case "reserved":
			st.Reserved += c.Count
		case "shipped":
			st.Shipped += c.Count
		case "deployed":
			st.Deployed += c.Count
		case "returned":
			st.Returned += c.Count
		case "scrapped":
			st.Scrapped += c.Count
		}
	}
	for _, r := range rows {
		view := SDWANProjectView{SDWANProject: r}
		if st := statMap[r.ID]; st != nil {
			view.Stat = *st
		}
		out = append(out, view)
	}
	return out, nil
}

// CreateSDWANProject 新增项目。
func (s *Service) CreateSDWANProject(ctx context.Context, req *SDWANProjectReq, p *principal.Info) (*entity.SDWANProject, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	status := 1
	if req.Status != nil {
		status = *req.Status
	}
	if req.EndedAt != nil && req.StartedAt != nil && req.EndedAt.Before(*req.StartedAt) {
		return nil, errs.Invalid("结束时间不能早于开始时间")
	}
	// 编码唯一（同租户内）：显式校验，避免不同数据库对唯一索引行为不一致
	code := strings.ToLower(strings.TrimSpace(req.Code))
	var dup int64
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANProject{}).
		Where("tenant_id = ? AND code = ?", tenantID, code).Count(&dup).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if dup > 0 {
		return nil, errs.Invalid("项目编码已存在")
	}
	now := time.Now()
	row := &entity.SDWANProject{
		Base:        entity.Base{ID: id.Next(), CreateBy: userID, UpdateBy: userID, CreateTime: now, UpdateTime: &now},
		TenantID:    tenantID,
		Code:        code,
		Name:        strings.TrimSpace(req.Name),
		Customer:    strings.TrimSpace(req.Customer),
		Owner:       strings.TrimSpace(req.Owner),
		Contact:     strings.TrimSpace(req.Contact),
		Phone:       strings.TrimSpace(req.Phone),
		Location:    strings.TrimSpace(req.Location),
		Description: req.Description,
		Status:      status,
		StartedAt:   req.StartedAt,
		EndedAt:     req.EndedAt,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		if isSDWANDuplicateErr(err) {
			return nil, errs.Invalid("项目编码已存在")
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return row, nil
}

// UpdateSDWANProject 修改项目。
//
// 项目改名时同步更新库存设备上的项目名称快照（project_id 不变），
// 保证台账与流水展示与项目档案一致；历史流水的 project 文字保留原值以便追溯。
func (s *Service) UpdateSDWANProject(ctx context.Context, projectID uint64, req *SDWANProjectReq, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	if req.EndedAt != nil && req.StartedAt != nil && req.EndedAt.Before(*req.StartedAt) {
		return errs.Invalid("结束时间不能早于开始时间")
	}
	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row entity.SDWANProject
		if err := tx.WithContext(ctx).Where("id = ? AND tenant_id = ?", projectID, tenantID).Take(&row).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return errs.ErrProjectNotFound
			}
			return errs.ErrDB.WithErr(err)
		}
		updates := map[string]any{
			"name": req.Name, "customer": req.Customer, "owner": req.Owner,
			"contact": req.Contact, "phone": req.Phone, "location": req.Location,
			"description": req.Description, "started_at": req.StartedAt, "ended_at": req.EndedAt,
			"update_by": userID, "update_time": time.Now(),
		}
		if req.Status != nil {
			updates["status"] = *req.Status
		}
		if err := tx.WithContext(ctx).Model(&entity.SDWANProject{}).
			Where("id = ? AND tenant_id = ?", projectID, tenantID).Updates(updates).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		newName := strings.TrimSpace(req.Name)
		if newName != "" && newName != row.Name {
			if err := tx.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
				Where("tenant_id = ? AND project_id = ?", tenantID, projectID).
				Updates(map[string]any{"project": newName, "update_time": time.Now()}).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
		}
		return nil
	})
}

// DeleteSDWANProject 删除项目（仍有设备归属时拒绝，避免台账失去归属）。
func (s *Service) DeleteSDWANProject(ctx context.Context, projectID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	var count int64
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
		Where("tenant_id = ? AND project_id = ? AND status NOT IN ?", tenantID, projectID, []string{"scrapped"}).
		Count(&count).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if count > 0 {
		return errs.Invalid("该项目下仍有设备，无法删除；可将项目停用")
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANProject{}).
		Where("id = ? AND tenant_id = ?", projectID, tenantID).
		Updates(map[string]any{"deleted": time.Now().UnixMilli(), "update_by": sdwanUserID(p), "update_time": time.Now()})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrProjectNotFound
	}
	return nil
}

// resolveSDWANProject 解析出库/预留时的项目入参，返回项目记录。
//
// 支持两种方式：projectId 指定项目档案；仅传 project 名称时按名称匹配已有项目，
// 匹配不到则报错（要求先在「项目档案」建立项目），避免脏数据。
func (s *Service) resolveSDWANProject(ctx context.Context, tx *gorm.DB, tenantID, projectID uint64, projectName string) (*entity.SDWANProject, error) {
	projectName = strings.TrimSpace(projectName)
	if projectID > 0 {
		var proj entity.SDWANProject
		if err := tx.WithContext(ctx).
			Where("id = ? AND tenant_id = ? AND deleted = 0", projectID, tenantID).Take(&proj).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return nil, errs.ErrProjectNotFound
			}
			return nil, errs.ErrDB.WithErr(err)
		}
		if proj.Status != 1 {
			return nil, errs.ErrProjectNotFound
		}
		return &proj, nil
	}
	if projectName == "" {
		return nil, errs.Invalid("出库/预留必须选择项目")
	}
	var proj entity.SDWANProject
	if err := tx.WithContext(ctx).
		Where("tenant_id = ? AND name = ? AND deleted = 0", tenantID, projectName).
		Take(&proj).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, errs.Invalid("项目「" + projectName + "」不存在，请先在「SDWAN → 项目档案」创建")
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	if proj.Status != 1 {
		return nil, errs.ErrProjectNotFound
	}
	return &proj, nil
}
