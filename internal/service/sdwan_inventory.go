package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// ---------------------------------------------------------------------------
// 设备型号
// ---------------------------------------------------------------------------

// SDWANDeviceModelReq 设备型号入参。
type SDWANDeviceModelReq struct {
	Code        string `json:"code" binding:"required,max=64"`
	Name        string `json:"name" binding:"required,max=128"`
	Vendor      string `json:"vendor" binding:"max=128"`
	CPU         string `json:"cpu" binding:"max=128"`
	MemoryGB    int    `json:"memoryGb"`
	StorageGB   int    `json:"storageGb"`
	Ports       string `json:"ports" binding:"max=255"`
	OS          string `json:"os" binding:"max=64"`
	Firmware    string `json:"firmware" binding:"max=64"`
	Description string `json:"description" binding:"max=512"`
	Status      *int   `json:"status"`
}

// ListSDWANDeviceModels 型号列表（不分页，型号数量通常有限）。
func (s *Service) ListSDWANDeviceModels(ctx context.Context, p *principal.Info, keyword string, status *int) ([]entity.SDWANDeviceModel, error) {
	tenantID := sdwanTenantID(p)
	q := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANDeviceModel{}).Where("tenant_id = ?", tenantID)
	if kw := strings.TrimSpace(keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("code LIKE ? OR name LIKE ? OR vendor LIKE ?", like, like, like)
	}
	if status != nil {
		q = q.Where("status = ?", *status)
	}
	var rows []entity.SDWANDeviceModel
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return rows, nil
}

// CreateSDWANDeviceModel 新增型号。
func (s *Service) CreateSDWANDeviceModel(ctx context.Context, req *SDWANDeviceModelReq, p *principal.Info) (*entity.SDWANDeviceModel, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	code := strings.ToLower(strings.TrimSpace(req.Code))
	if code == "" {
		return nil, errs.Invalid("型号编码不能为空")
	}
	status := 1
	if req.Status != nil {
		status = *req.Status
	}
	now := time.Now()
	row := &entity.SDWANDeviceModel{
		Base:     entity.Base{ID: id.Next(), CreateBy: userID, UpdateBy: userID, CreateTime: now, UpdateTime: &now},
		TenantID: tenantID, Code: code, Name: strings.TrimSpace(req.Name), Vendor: req.Vendor,
		CPU: req.CPU, MemoryGB: req.MemoryGB, StorageGB: req.StorageGB, Ports: req.Ports,
		OS: req.OS, Firmware: req.Firmware, Description: req.Description, Status: status,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		if isSDWANDuplicateErr(err) {
			return nil, errs.Invalid("型号编码已存在")
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return row, nil
}

// UpdateSDWANDeviceModel 修改型号。
func (s *Service) UpdateSDWANDeviceModel(ctx context.Context, modelID uint64, req *SDWANDeviceModelReq, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	var row entity.SDWANDeviceModel
	if err := s.Repo.DB.WithContext(ctx).Where("id = ? AND tenant_id = ?", modelID, tenantID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errs.ErrInventoryModel
		}
		return errs.ErrDB.WithErr(err)
	}
	updates := map[string]any{
		"name": req.Name, "vendor": req.Vendor, "cpu": req.CPU, "memory_gb": req.MemoryGB,
		"storage_gb": req.StorageGB, "ports": req.Ports, "os": req.OS, "firmware": req.Firmware,
		"description": req.Description, "update_by": sdwanUserID(p), "update_time": time.Now(),
	}
	if code := strings.ToLower(strings.TrimSpace(req.Code)); code != "" && code != row.Code {
		var count int64
		if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANDeviceModel{}).
			Where("tenant_id = ? AND code = ? AND id <> ?", tenantID, code, modelID).Count(&count).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if count > 0 {
			return errs.Invalid("型号编码已存在")
		}
		updates["code"] = code
	}
	if req.Status != nil {
		updates["status"] = *req.Status
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANDeviceModel{}).
		Where("id = ? AND tenant_id = ?", modelID, tenantID).Updates(updates)
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrInventoryModel
	}
	return nil
}

// DeleteSDWANDeviceModel 删除型号（有库存设备引用时拒绝）。
func (s *Service) DeleteSDWANDeviceModel(ctx context.Context, modelID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	var count int64
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
		Where("tenant_id = ? AND model_id = ?", tenantID, modelID).Count(&count).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if count > 0 {
		return errs.Invalid("该型号下仍有库存设备，无法删除")
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANDeviceModel{}).
		Where("id = ? AND tenant_id = ?", modelID, tenantID).
		Updates(map[string]any{"deleted": time.Now().UnixMilli(), "update_by": sdwanUserID(p), "update_time": time.Now()})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrInventoryModel
	}
	return nil
}

// ---------------------------------------------------------------------------
// 仓库
// ---------------------------------------------------------------------------

// SDWANWarehouseReq 仓库入参。
type SDWANWarehouseReq struct {
	Code     string `json:"code" binding:"required,max=64"`
	Name     string `json:"name" binding:"required,max=128"`
	Location string `json:"location" binding:"max=255"`
	Contact  string `json:"contact" binding:"max=128"`
	Phone    string `json:"phone" binding:"max=32"`
	Status   *int   `json:"status"`
}

// ListSDWANWarehouses 仓库列表。
func (s *Service) ListSDWANWarehouses(ctx context.Context, p *principal.Info, keyword string) ([]entity.SDWANWarehouse, error) {
	tenantID := sdwanTenantID(p)
	q := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANWarehouse{}).Where("tenant_id = ?", tenantID)
	if kw := strings.TrimSpace(keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("code LIKE ? OR name LIKE ? OR location LIKE ?", like, like, like)
	}
	var rows []entity.SDWANWarehouse
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return rows, nil
}

// CreateSDWANWarehouse 新增仓库。
func (s *Service) CreateSDWANWarehouse(ctx context.Context, req *SDWANWarehouseReq, p *principal.Info) (*entity.SDWANWarehouse, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	status := 1
	if req.Status != nil {
		status = *req.Status
	}
	now := time.Now()
	row := &entity.SDWANWarehouse{
		Base:     entity.Base{ID: id.Next(), CreateBy: userID, UpdateBy: userID, CreateTime: now, UpdateTime: &now},
		TenantID: tenantID, Code: strings.ToLower(strings.TrimSpace(req.Code)), Name: strings.TrimSpace(req.Name),
		Location: req.Location, Contact: req.Contact, Phone: req.Phone, Status: status,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		if isSDWANDuplicateErr(err) {
			return nil, errs.Invalid("仓库编码已存在")
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return row, nil
}

// UpdateSDWANWarehouse 修改仓库。
func (s *Service) UpdateSDWANWarehouse(ctx context.Context, warehouseID uint64, req *SDWANWarehouseReq, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	updates := map[string]any{
		"name": req.Name, "location": req.Location, "contact": req.Contact, "phone": req.Phone,
		"update_by": sdwanUserID(p), "update_time": time.Now(),
	}
	if req.Status != nil {
		updates["status"] = *req.Status
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANWarehouse{}).
		Where("id = ? AND tenant_id = ?", warehouseID, tenantID).Updates(updates)
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrInventoryWarehouse
	}
	return nil
}

// DeleteSDWANWarehouse 删除仓库（有设备引用时拒绝）。
func (s *Service) DeleteSDWANWarehouse(ctx context.Context, warehouseID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	var count int64
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
		Where("tenant_id = ? AND warehouse_id = ? AND status NOT IN ?", tenantID, warehouseID, []string{"scrapped"}).
		Count(&count).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if count > 0 {
		return errs.Invalid("该仓库下仍有设备，无法删除")
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANWarehouse{}).
		Where("id = ? AND tenant_id = ?", warehouseID, tenantID).
		Updates(map[string]any{"deleted": time.Now().UnixMilli(), "update_by": sdwanUserID(p), "update_time": time.Now()})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrInventoryWarehouse
	}
	return nil
}

// ---------------------------------------------------------------------------
// 库存设备
// ---------------------------------------------------------------------------

// SDWANInventoryDeviceReq 设备入库/编辑入参。
type SDWANInventoryDeviceReq struct {
	DeviceID      string     `json:"deviceId" binding:"required,max=64"`
	SN            string     `json:"sn" binding:"max=128"`
	ModelID       uint64     `json:"modelId,string"`
	WarehouseID   uint64     `json:"warehouseId,string"`
	Project       string     `json:"project" binding:"max=128"`
	ProjectID     uint64     `json:"projectId,string"`
	Customer      string     `json:"customer" binding:"max=128"`
	BatchNo       string     `json:"batchNo" binding:"max=64"`
	PurchaseAt    *time.Time `json:"purchaseAt"`
	WarrantyUntil *time.Time `json:"warrantyUntil"`
	Firmware      string     `json:"firmware" binding:"max=64"`
	RemarkInfo    string     `json:"remarkInfo" binding:"max=512"`
	Remark        string     `json:"remark" binding:"max=500"`
}

// SDWANInventoryQuery 库存查询。
type SDWANInventoryQuery struct {
	Keyword     string `form:"keyword"`
	Status      string `form:"status"`
	Project     string `form:"project"`
	ProjectID   uint64 `form:"projectId"`
	ModelID     uint64 `form:"modelId"`
	WarehouseID uint64 `form:"warehouseId"`
	Page        int    `form:"page"`
	PageSize    int    `form:"pageSize"`
}

// SDWANInventoryActionReq 库存动作。
type SDWANInventoryActionReq struct {
	Action      string `json:"action" binding:"required"` // reserve|outbound|transfer|return|scrap|restock
	WarehouseID uint64 `json:"warehouseId,string"`
	// ProjectID 指定项目档案（推荐，界面下拉选择）；Project 为项目名称，
	// 仅在未传 ProjectID 时按名称匹配，用于历史接口兼容。
	ProjectID uint64 `json:"projectId,string"`
	Project   string `json:"project" binding:"max=128"`
	Customer  string `json:"customer" binding:"max=128"`
	Reason    string `json:"reason" binding:"max=255"`
}

// ListSDWANInventoryDevices 库存设备分页列表。
func (s *Service) ListSDWANInventoryDevices(ctx context.Context, q *SDWANInventoryQuery, p *principal.Info) ([]entity.SDWANInventoryDevice, int64, error) {
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)
	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).Where("tenant_id = ?", tenantID)
	if kw := strings.TrimSpace(q.Keyword); kw != "" {
		like := "%" + kw + "%"
		tx = tx.Where("device_id LIKE ? OR sn LIKE ? OR project LIKE ? OR batch_no LIKE ?", like, like, like, like)
	}
	if v := strings.TrimSpace(q.Status); v != "" && v != "all" {
		tx = tx.Where("status = ?", v)
	}
	if q.ProjectID > 0 {
		tx = tx.Where("project_id = ?", q.ProjectID)
	} else if v := strings.TrimSpace(q.Project); v != "" {
		tx = tx.Where("project = ?", v)
	}
	if q.ModelID > 0 {
		tx = tx.Where("model_id = ?", q.ModelID)
	}
	if q.WarehouseID > 0 {
		tx = tx.Where("warehouse_id = ?", q.WarehouseID)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	var rows []entity.SDWANInventoryDevice
	if err := tx.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return rows, total, nil
}

// GetSDWANInventoryDevice 设备详情（按 ID 或 deviceId）。
func (s *Service) GetSDWANInventoryDevice(ctx context.Context, id uint64, deviceID string, p *principal.Info) (*entity.SDWANInventoryDevice, error) {
	tenantID := sdwanTenantID(p)
	q := s.Repo.DB.WithContext(ctx).Where("tenant_id = ?", tenantID)
	if id > 0 {
		q = q.Where("id = ?", id)
	} else {
		q = q.Where("device_id = ?", strings.TrimSpace(deviceID))
	}
	var row entity.SDWANInventoryDevice
	if err := q.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrInventoryNotFound
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return &row, nil
}

// CreateSDWANInventoryDevice 设备入库。
func (s *Service) CreateSDWANInventoryDevice(ctx context.Context, req *SDWANInventoryDeviceReq, p *principal.Info) (*entity.SDWANInventoryDevice, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	deviceID := strings.TrimSpace(req.DeviceID)
	if deviceID == "" {
		return nil, errs.Invalid("设备唯一标识不能为空")
	}
	if len(deviceID) > 64 {
		return nil, errs.Invalid("设备唯一标识不能超过 64 字符")
	}
	var exist int64
	// 设备标识全局唯一（含已删除/已报废），避免同一物理设备被重复登记到不同租户。
	if err := s.Repo.DB.WithContext(ctx).Unscoped().Model(&entity.SDWANInventoryDevice{}).
		Where("device_id = ?", deviceID).Count(&exist).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if exist > 0 {
		return nil, errs.ErrInventoryExists
	}
	model, warehouse, err := s.inventoryRefs(ctx, tenantID, req.ModelID, req.WarehouseID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	row := &entity.SDWANInventoryDevice{
		Base:     entity.Base{ID: id.Next(), CreateBy: userID, UpdateBy: userID, CreateTime: now, UpdateTime: &now, Remark: req.Remark},
		TenantID: tenantID, DeviceID: deviceID, SN: strings.TrimSpace(req.SN),
		ModelID: model.ID, ModelCode: model.Code, WarehouseID: warehouse.ID, WarehouseCode: warehouse.Code,
		Status: "in_stock", Project: req.Project, ProjectID: req.ProjectID, Customer: req.Customer, BatchNo: req.BatchNo,
		PurchaseAt: req.PurchaseAt, WarrantyUntil: req.WarrantyUntil, Firmware: req.Firmware,
		RemarkInfo: req.RemarkInfo,
	}
	err = s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(row).Error; err != nil {
			if isSDWANDuplicateErr(err) {
				return errs.ErrInventoryExists
			}
			return errs.ErrDB.WithErr(err)
		}
		return s.appendStockMovement(tx, tenantID, row, "inbound", 0, warehouse.ID, req.Project, userID, "设备入库")
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

// UpdateSDWANInventoryDevice 修改设备基础信息（deviceId/SN 不可变）。
func (s *Service) UpdateSDWANInventoryDevice(ctx context.Context, inventoryID uint64, req *SDWANInventoryDeviceReq, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	var row entity.SDWANInventoryDevice
	if err := s.Repo.DB.WithContext(ctx).Where("id = ? AND tenant_id = ?", inventoryID, tenantID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errs.ErrInventoryNotFound
		}
		return errs.ErrDB.WithErr(err)
	}
	updates := map[string]any{
		"project": req.Project, "project_id": req.ProjectID, "customer": req.Customer, "batch_no": req.BatchNo,
		"purchase_at": req.PurchaseAt, "warranty_until": req.WarrantyUntil, "firmware": req.Firmware,
		"remark_info": req.RemarkInfo, "update_by": sdwanUserID(p), "update_time": time.Now(),
	}
	if req.Remark != "" {
		updates["remark"] = req.Remark
	}
	if req.ModelID > 0 && req.ModelID != row.ModelID {
		model, _, err := s.inventoryRefs(ctx, tenantID, req.ModelID, row.WarehouseID)
		if err != nil {
			return err
		}
		updates["model_id"], updates["model_code"] = model.ID, model.Code
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
		Where("id = ? AND tenant_id = ?", inventoryID, tenantID).Updates(updates)
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	return nil
}

// DeleteSDWANInventoryDevice 删除库存设备（已部署/已出库设备不允许直接删除）。
func (s *Service) DeleteSDWANInventoryDevice(ctx context.Context, inventoryID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	var row entity.SDWANInventoryDevice
	if err := s.Repo.DB.WithContext(ctx).Where("id = ? AND tenant_id = ?", inventoryID, tenantID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errs.ErrInventoryNotFound
		}
		return errs.ErrDB.WithErr(err)
	}
	if row.Status == "shipped" || row.Status == "deployed" {
		return errs.Invalid("设备已出库/已部署，请先退回或报废")
	}
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
		Where("id = ? AND tenant_id = ?", inventoryID, tenantID).
		Updates(map[string]any{"deleted": time.Now().UnixMilli(), "update_by": sdwanUserID(p), "update_time": time.Now()})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	return nil
}

// ChangeSDWANInventoryStatus 执行库存动作。
func (s *Service) ChangeSDWANInventoryStatus(ctx context.Context, inventoryID uint64, req *SDWANInventoryActionReq, p *principal.Info) (*entity.SDWANInventoryDevice, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	var out *entity.SDWANInventoryDevice
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row entity.SDWANInventoryDevice
		if err := tx.Where("id = ? AND tenant_id = ?", inventoryID, tenantID).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errs.ErrInventoryNotFound
			}
			return errs.ErrDB.WithErr(err)
		}
		now := time.Now()
		updates := map[string]any{"update_by": userID, "update_time": now}
		fromWarehouse, toWarehouse := row.WarehouseID, row.WarehouseID
		kind := action
		switch action {
		case "reserve":
			if row.Status != "in_stock" {
				return errs.ErrInventoryStatus
			}
			proj, err := s.resolveSDWANProject(ctx, tx, tenantID, req.ProjectID, req.Project)
			if err != nil {
				return err
			}
			customer := req.Customer
			if strings.TrimSpace(customer) == "" {
				customer = proj.Customer
			}
			updates["status"], updates["project"], updates["project_id"], updates["customer"] =
				"reserved", proj.Name, proj.ID, customer
			req.Project = proj.Name
		case "outbound":
			if row.Status != "in_stock" && row.Status != "reserved" {
				return errs.ErrInventoryStatus
			}
			proj, err := s.resolveSDWANProject(ctx, tx, tenantID, req.ProjectID, req.Project)
			if err != nil {
				return err
			}
			customer := req.Customer
			if strings.TrimSpace(customer) == "" {
				customer = proj.Customer
			}
			updates["status"], updates["project"], updates["project_id"], updates["customer"] =
				"shipped", proj.Name, proj.ID, customer
			req.Project = proj.Name
		case "transfer":
			if req.WarehouseID == 0 {
				return errs.Invalid("调拨必须选择目标仓库")
			}
			warehouse, err := s.inventoryWarehouse(ctx, tx, tenantID, req.WarehouseID)
			if err != nil {
				return err
			}
			updates["warehouse_id"], updates["warehouse_code"] = warehouse.ID, warehouse.Code
			toWarehouse = warehouse.ID
		case "return":
			if row.Status != "shipped" && row.Status != "deployed" {
				return errs.ErrInventoryStatus
			}
			if req.WarehouseID > 0 {
				warehouse, err := s.inventoryWarehouse(ctx, tx, tenantID, req.WarehouseID)
				if err != nil {
					return err
				}
				updates["warehouse_id"], updates["warehouse_code"] = warehouse.ID, warehouse.Code
				toWarehouse = warehouse.ID
			}
			updates["status"] = "returned"
		case "restock":
			if row.Status != "returned" {
				return errs.ErrInventoryStatus
			}
			updates["status"] = "in_stock"
		case "scrap":
			if row.Status == "scrapped" {
				return errs.ErrInventoryStatus
			}
			updates["status"] = "scrapped"
		default:
			return errs.Invalid("不支持的库存动作: " + action)
		}
		if err := tx.Model(&entity.SDWANInventoryDevice{}).Where("id = ? AND tenant_id = ?", row.ID, tenantID).
			Updates(updates).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		row.Status = valueString(updates["status"], row.Status)
		if p, ok := updates["project"].(string); ok {
			row.Project = p
		}
		if pid, ok := updates["project_id"].(uint64); ok {
			row.ProjectID = pid
		}
		if strings.TrimSpace(req.Reason) == "" {
			req.Reason = "库存操作 " + action
		}
		if err := s.appendStockMovement(tx, tenantID, &row, kind, fromWarehouse, toWarehouse, req.Project, userID, req.Reason); err != nil {
			return err
		}
		out = &row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListSDWANStockMovements 出入库流水。
func (s *Service) ListSDWANStockMovements(ctx context.Context, q *SDWANInventoryQuery, p *principal.Info) ([]entity.SDWANStockMovement, int64, error) {
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)
	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANStockMovement{}).Where("tenant_id = ?", tenantID)
	if kw := strings.TrimSpace(q.Keyword); kw != "" {
		like := "%" + kw + "%"
		tx = tx.Where("device_id LIKE ? OR sn LIKE ? OR project LIKE ?", like, like, like)
	}
	if v := strings.TrimSpace(q.Status); v != "" && v != "all" {
		tx = tx.Where("kind = ?", v)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	var rows []entity.SDWANStockMovement
	if err := tx.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return rows, total, nil
}

// SDWANAgentAuthorizationInfo 查询设备在库存台账中的授权信息（心跳/Web 使用）。
func (s *Service) SDWANAgentAuthorizationInfo(ctx context.Context, tenantID, nodeID uint64, deviceID string) *SDWANAgentAuthorization {
	return s.sdwanAgentAuthorization(ctx, s.Repo.DB, tenantID, nodeID, deviceID)
}

// sdwanAgentAuthorization 与 SDWANAgentAuthorizationInfo 相同，但允许在事务内查询。
func (s *Service) sdwanAgentAuthorization(ctx context.Context, db *gorm.DB, tenantID, nodeID uint64, deviceID string) *SDWANAgentAuthorization {
	required := s.Cfg != nil && s.Cfg.SDWAN.InventoryRequired
	out := &SDWANAgentAuthorization{Required: required, DeviceID: strings.TrimSpace(deviceID)}
	q := db.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).Where("tenant_id = ?", tenantID)
	if deviceID != "" {
		q = q.Where("device_id = ?", deviceID)
	} else if nodeID > 0 {
		q = q.Where("node_id = ?", nodeID)
	} else {
		return out
	}
	var row entity.SDWANInventoryDevice
	if err := q.Take(&row).Error; err != nil {
		return out
	}
	out.Registered = true
	out.DeviceID = row.DeviceID
	out.Status = row.Status
	out.ModelCode = row.ModelCode
	out.Project = row.Project
	out.Customer = row.Customer
	out.Warehouse = row.WarehouseCode
	if row.WarrantyUntil != nil {
		out.WarrantyUntil = row.WarrantyUntil.Format("2006-01-02")
	}
	var model entity.SDWANDeviceModel
	if row.ModelID > 0 {
		_ = db.WithContext(ctx).Where("id = ?", row.ModelID).Take(&model).Error
		out.ModelName = model.Name
	}
	return out
}

// BindSDWANInventoryOnEnroll 入网时把设备与库存台账对账（供 Submit 调用）。
func (s *Service) BindSDWANInventoryOnEnroll(ctx context.Context, tx *gorm.DB, tenantID uint64, deviceID, sn string, nodeID uint64) error {
	required := s.Cfg != nil && s.Cfg.SDWAN.InventoryRequired
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		if required {
			return errs.ErrInventoryRequired
		}
		return nil
	}
	var row entity.SDWANInventoryDevice
	err := tx.WithContext(ctx).Where("tenant_id = ? AND device_id = ?", tenantID, deviceID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if required {
			return errs.ErrInventoryRequired
		}
		return nil
	}
	if err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if sn != "" && row.SN != "" && !strings.EqualFold(strings.TrimSpace(sn), strings.TrimSpace(row.SN)) {
		return errs.ErrIdentityMismatch
	}
	switch row.Status {
	case "shipped", "reserved":
		// 允许入网，下面置为已部署
	case "deployed":
		// 重复提交幂等
	case "scrapped", "returned":
		return errs.ErrInventoryStatus
	default:
		return errs.Invalid("设备尚未出库，请先在库存管理办理出库")
	}
	now := time.Now()
	if err := tx.WithContext(ctx).Model(&entity.SDWANInventoryDevice{}).
		Where("id = ? AND tenant_id = ?", row.ID, tenantID).
		Updates(map[string]any{
			"status": "deployed", "node_id": nodeID, "last_seen": now, "update_time": now,
		}).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	return s.appendStockMovement(tx, tenantID, &row, "deploy", row.WarehouseID, row.WarehouseID, row.Project, 0, "设备入网部署")
}

func (s *Service) inventoryRefs(ctx context.Context, tenantID, modelID, warehouseID uint64) (*entity.SDWANDeviceModel, *entity.SDWANWarehouse, error) {
	var model entity.SDWANDeviceModel
	if modelID == 0 {
		return nil, nil, errs.Invalid("请选择设备型号")
	}
	if err := s.Repo.DB.WithContext(ctx).Where("id = ? AND tenant_id = ? AND status = ?", modelID, tenantID, 1).Take(&model).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, errs.ErrInventoryModel
		}
		return nil, nil, errs.ErrDB.WithErr(err)
	}
	warehouse, err := s.inventoryWarehouse(ctx, s.Repo.DB, tenantID, warehouseID)
	if err != nil {
		return nil, nil, err
	}
	return &model, warehouse, nil
}

func (s *Service) inventoryWarehouse(ctx context.Context, tx *gorm.DB, tenantID, warehouseID uint64) (*entity.SDWANWarehouse, error) {
	if warehouseID == 0 {
		return nil, errs.Invalid("请选择仓库")
	}
	var row entity.SDWANWarehouse
	if err := tx.WithContext(ctx).Where("id = ? AND tenant_id = ? AND status = ?", warehouseID, tenantID, 1).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrInventoryWarehouse
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return &row, nil
}

func (s *Service) appendStockMovement(tx *gorm.DB, tenantID uint64, row *entity.SDWANInventoryDevice, kind string, from, to uint64, project string, userID uint64, reason string) error {
	m := &entity.SDWANStockMovement{
		Base:     entity.Base{ID: id.Next(), CreateBy: userID, CreateTime: time.Now()},
		TenantID: tenantID, InventoryID: row.ID, DeviceID: row.DeviceID, SN: row.SN, Kind: kind,
		FromWarehouse: from, ToWarehouse: to, Project: project, ProjectID: row.ProjectID,
		Operator: strconv.FormatUint(userID, 10),
		Reason:   reason, OccurredAt: time.Now(),
	}
	if err := tx.Create(m).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

func valueString(v any, fallback string) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return fallback
}
