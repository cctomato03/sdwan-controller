package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// ---------------------------------------------------------------------------
// 流量采集（指标 38 / 40）
//
// 语义：管理员按「虚拟网络」维度创建采集任务（conntrack / netflow / pcap），
// 可限定到网络内的单个节点（NodeID=0 表示全网节点）。采集结果以
// sdwan_traffic_record 逐条留存，可按网络/节点/任务/应用/五元组检索与导出。
//
// 设计要点：
//   - NetworkID 必填，从结构上保证「按网络维度分别采集」；
//   - 任务的开启/停止即 Status 在 running / stopped 之间切换；
//   - 结果写入接口同时服务于节点上报与外部探针，按租户 + 网络 + 节点校验归属。
// ---------------------------------------------------------------------------

const (
	sdwanTrafficTaskTypeConntrack = "conntrack"
	sdwanTrafficTaskTypeNetflow   = "netflow"
	sdwanTrafficTaskTypePcap      = "pcap"

	sdwanTrafficTaskStatusRunning = "running"
	sdwanTrafficTaskStatusStopped = "stopped"
	sdwanTrafficTaskStatusError   = "error"

	// sdwanTrafficIngestMaxRecords 单次上报记录条数上限，避免一次请求压垮库。
	sdwanTrafficIngestMaxRecords = 2000
)

// SDWANTrafficTaskReq 采集任务新增/编辑入参。
type SDWANTrafficTaskReq struct {
	Name      string `json:"name" binding:"required,max=128"`
	NetworkID uint64 `json:"networkId,string" binding:"required"`
	NodeID    uint64 `json:"nodeId,string"`
	Type      string `json:"type" binding:"required"`
	Filter    string `json:"filter"`
	Target    string `json:"target" binding:"max=255"`
	Interval  int    `json:"interval"`
	Status    string `json:"status"`
	Remark    string `json:"remark" binding:"max=255"`
}

// SDWANTrafficTaskQuery 采集任务列表查询参数。
type SDWANTrafficTaskQuery struct {
	NetworkID uint64 `form:"networkId"`
	NodeID    uint64 `form:"nodeId"`
	Type      string `form:"type"`
	Status    string `form:"status"`
	Keyword   string `form:"keyword"`
}

// SDWANTrafficRecordQuery 流量记录分页查询参数。
type SDWANTrafficRecordQuery struct {
	TaskID    uint64 `form:"taskId"`
	NetworkID uint64 `form:"networkId"`
	NodeID    uint64 `form:"nodeId"`
	App       string `form:"app"`
	Protocol  string `form:"protocol"`
	Src       string `form:"src"`
	Dst       string `form:"dst"`
	Page      int    `form:"page"`
	PageSize  int    `form:"pageSize"`
}

// SDWANTrafficRecordReq 单条流量记录上报入参。
type SDWANTrafficRecordReq struct {
	TaskID    uint64    `json:"taskId,string"`
	NetworkID uint64    `json:"networkId,string" binding:"required"`
	NodeID    uint64    `json:"nodeId,string"`
	Src       string    `json:"src" binding:"max=64"`
	Dst       string    `json:"dst" binding:"max=64"`
	Protocol  string    `json:"protocol" binding:"max=16"`
	SrcPort   int       `json:"srcPort"`
	DstPort   int       `json:"dstPort"`
	Bytes     int64     `json:"bytes"`
	Packets   int64     `json:"packets"`
	App       string    `json:"app" binding:"max=64"`
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt"`
}

// SDWANTrafficIngestReq 批量上报流量记录入参（全有或全无）。
type SDWANTrafficIngestReq struct {
	Records []SDWANTrafficRecordReq `json:"records" binding:"required"`
}

// SDWANTrafficIngestResp 上报结果。
type SDWANTrafficIngestResp struct {
	Accepted int `json:"accepted"`
}

// normalizeSDWANTrafficTaskType 校验并归一化采集类型。
func normalizeSDWANTrafficTaskType(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case sdwanTrafficTaskTypeConntrack:
		return sdwanTrafficTaskTypeConntrack, nil
	case sdwanTrafficTaskTypeNetflow:
		return sdwanTrafficTaskTypeNetflow, nil
	case sdwanTrafficTaskTypePcap:
		return sdwanTrafficTaskTypePcap, nil
	}
	return "", errs.Invalid("采集类型仅支持 conntrack、netflow、pcap")
}

// normalizeSDWANTrafficTaskStatus 校验并归一化任务状态。
func normalizeSDWANTrafficTaskStatus(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", sdwanTrafficTaskStatusStopped:
		return sdwanTrafficTaskStatusStopped, nil
	case sdwanTrafficTaskStatusRunning:
		return sdwanTrafficTaskStatusRunning, nil
	case sdwanTrafficTaskStatusError:
		return sdwanTrafficTaskStatusError, nil
	}
	return "", errs.Invalid("任务状态仅支持 running、stopped、error")
}

// ListSDWANTrafficTasks 采集任务列表（按网络/节点/类型/状态/关键字筛选）。
func (s *Service) ListSDWANTrafficTasks(ctx context.Context, q *SDWANTrafficTaskQuery, p *principal.Info) ([]entity.SDWANTrafficTask, error) {
	if q == nil {
		q = &SDWANTrafficTaskQuery{}
	}
	tenantID := sdwanTenantID(p)
	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTrafficTask{}).Where("tenant_id = ?", tenantID)
	if q.NetworkID > 0 {
		query = query.Where("network_id = ?", q.NetworkID)
	}
	if q.NodeID > 0 {
		query = query.Where("node_id = ?", q.NodeID)
	}
	if v := strings.TrimSpace(q.Type); v != "" && v != "all" {
		query = query.Where("type = ?", strings.ToLower(v))
	}
	if v := strings.TrimSpace(q.Status); v != "" && v != "all" {
		query = query.Where("status = ?", strings.ToLower(v))
	}
	if kw := strings.TrimSpace(q.Keyword); kw != "" {
		like := "%" + kw + "%"
		query = query.Where("name LIKE ? OR target LIKE ? OR filter LIKE ?", like, like, like)
	}
	var rows []entity.SDWANTrafficTask
	if err := query.Order("id DESC").Find(&rows).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return rows, nil
}

// GetSDWANTrafficTask 读取单个采集任务（含归属校验）。
func (s *Service) GetSDWANTrafficTask(ctx context.Context, taskID uint64, p *principal.Info) (*entity.SDWANTrafficTask, error) {
	return s.loadSDWANTrafficTask(ctx, sdwanTenantID(p), taskID)
}

// loadSDWANTrafficTask 内部按租户加载采集任务。
func (s *Service) loadSDWANTrafficTask(ctx context.Context, tenantID, taskID uint64) (*entity.SDWANTrafficTask, error) {
	var row entity.SDWANTrafficTask
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", taskID, tenantID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrTrafficTaskNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &row, nil
}

// validateSDWANTrafficTask 校验并归一化任务入参，返回可落库字段。
func (s *Service) validateSDWANTrafficTask(ctx context.Context, tenantID uint64, req *SDWANTrafficTaskReq) (typ, status string, err error) {
	if req == nil {
		return "", "", errs.Invalid("请求参数不能为空")
	}
	if strings.TrimSpace(req.Name) == "" {
		return "", "", errs.Invalid("任务名称不能为空")
	}
	if req.NetworkID == 0 {
		return "", "", errs.Invalid("必须指定采集所属的虚拟网络")
	}
	if _, lerr := s.loadSDWANNetwork(ctx, tenantID, req.NetworkID); lerr != nil {
		return "", "", lerr
	}
	if req.NodeID > 0 {
		if _, nerr := s.loadSDWANNode(ctx, tenantID, req.NodeID); nerr != nil {
			return "", "", nerr
		}
		bound, berr := sdwanTableHas(ctx, s.Repo.DB, &entity.SDWANNodeNetwork{},
			"tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, req.NodeID, req.NetworkID)
		if berr != nil {
			return "", "", errs.ErrDB.WithErr(berr)
		}
		if !bound {
			return "", "", errs.ErrNodeNetworkNotFound
		}
	}
	typ, err = normalizeSDWANTrafficTaskType(req.Type)
	if err != nil {
		return "", "", err
	}
	status, err = normalizeSDWANTrafficTaskStatus(req.Status)
	if err != nil {
		return "", "", err
	}
	return typ, status, nil
}

// CreateSDWANTrafficTask 新建采集任务。
func (s *Service) CreateSDWANTrafficTask(ctx context.Context, req *SDWANTrafficTaskReq, p *principal.Info) (*entity.SDWANTrafficTask, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	typ, status, err := s.validateSDWANTrafficTask(ctx, tenantID, req)
	if err != nil {
		return nil, err
	}
	interval := req.Interval
	if interval <= 0 {
		interval = 60
	}
	now := time.Now()
	row := &entity.SDWANTrafficTask{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			UpdateBy:   userID,
			CreateTime: now,
			UpdateTime: &now,
			Remark:     req.Remark,
		},
		TenantID:  tenantID,
		Name:      strings.TrimSpace(req.Name),
		NetworkID: req.NetworkID,
		NodeID:    req.NodeID,
		Type:      typ,
		Filter:    strings.TrimSpace(req.Filter),
		Target:    strings.TrimSpace(req.Target),
		Interval:  interval,
		Status:    status,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return row, nil
}

// UpdateSDWANTrafficTask 编辑采集任务。
func (s *Service) UpdateSDWANTrafficTask(ctx context.Context, taskID uint64, req *SDWANTrafficTaskReq, p *principal.Info) (*entity.SDWANTrafficTask, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	row, err := s.loadSDWANTrafficTask(ctx, tenantID, taskID)
	if err != nil {
		return nil, err
	}
	typ, status, err := s.validateSDWANTrafficTask(ctx, tenantID, req)
	if err != nil {
		return nil, err
	}
	interval := req.Interval
	if interval <= 0 {
		interval = row.Interval
	}
	if interval <= 0 {
		interval = 60
	}
	now := time.Now()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTrafficTask{}).
		Where("id = ? AND tenant_id = ?", taskID, tenantID).
		Updates(map[string]any{
			"name":        strings.TrimSpace(req.Name),
			"network_id":  req.NetworkID,
			"node_id":     req.NodeID,
			"type":        typ,
			"filter":      strings.TrimSpace(req.Filter),
			"target":      strings.TrimSpace(req.Target),
			"interval":    interval,
			"status":      status,
			"remark":      req.Remark,
			"update_by":   userID,
			"update_time": now,
		})
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrTrafficTaskNotFound
	}
	return s.loadSDWANTrafficTask(ctx, tenantID, taskID)
}

// SetSDWANTrafficTaskStatus 开启/停止采集任务。
func (s *Service) SetSDWANTrafficTaskStatus(ctx context.Context, taskID uint64, status string, p *principal.Info) (*entity.SDWANTrafficTask, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	norm, err := normalizeSDWANTrafficTaskStatus(status)
	if err != nil {
		return nil, err
	}
	if norm != sdwanTrafficTaskStatusRunning && norm != sdwanTrafficTaskStatusStopped {
		return nil, errs.ErrTrafficTaskStatus
	}
	if _, err := s.loadSDWANTrafficTask(ctx, tenantID, taskID); err != nil {
		return nil, err
	}
	now := time.Now()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTrafficTask{}).
		Where("id = ? AND tenant_id = ?", taskID, tenantID).
		Updates(map[string]any{
			"status":      norm,
			"update_by":   userID,
			"update_time": now,
		})
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrTrafficTaskNotFound
	}
	return s.loadSDWANTrafficTask(ctx, tenantID, taskID)
}

// DeleteSDWANTrafficTask 删除采集任务（软删除，保留历史记录）。
func (s *Service) DeleteSDWANTrafficTask(ctx context.Context, taskID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTrafficTask{}).
		Where("id = ? AND tenant_id = ?", taskID, tenantID).
		Updates(map[string]any{
			"deleted":     time.Now().UnixMilli(),
			"update_by":   userID,
			"update_time": time.Now(),
		})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrTrafficTaskNotFound
	}
	return nil
}

// ListSDWANTrafficRecords 分页查询流量记录（按任务/网络/节点/应用/协议/五元组筛选）。
func (s *Service) ListSDWANTrafficRecords(ctx context.Context, q *SDWANTrafficRecordQuery, p *principal.Info) ([]entity.SDWANTrafficRecord, int64, error) {
	if q == nil {
		q = &SDWANTrafficRecordQuery{}
	}
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)
	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTrafficRecord{}).Where("tenant_id = ?", tenantID)
	if q.TaskID > 0 {
		query = query.Where("task_id = ?", q.TaskID)
	}
	if q.NetworkID > 0 {
		query = query.Where("network_id = ?", q.NetworkID)
	}
	if q.NodeID > 0 {
		query = query.Where("node_id = ?", q.NodeID)
	}
	if v := strings.TrimSpace(q.App); v != "" {
		query = query.Where("app = ?", v)
	}
	if v := strings.TrimSpace(q.Protocol); v != "" && v != "all" {
		query = query.Where("protocol = ?", strings.ToLower(v))
	}
	if v := strings.TrimSpace(q.Src); v != "" {
		query = query.Where("src = ?", v)
	}
	if v := strings.TrimSpace(q.Dst); v != "" {
		query = query.Where("dst = ?", v)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANTrafficRecord, 0, pageSize)
	if err := query.Order("started_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	if s.sdwanPrivacyMaskEnabled() {
		for i := range list {
			list[i].Src = sdwanMaskIPs(list[i].Src)
			list[i].Dst = sdwanMaskIPs(list[i].Dst)
		}
	}
	return list, total, nil
}

// IngestSDWANTrafficRecords 保存一批采集到的流量记录（全有或全无）。
//
// 每条记录都必须落到本租户下、属于该网络、且（若有）任务与网络一致，
// 任一不合法即整体拒绝，避免半成功造成统计口径混乱。
func (s *Service) IngestSDWANTrafficRecords(ctx context.Context, req *SDWANTrafficIngestReq, p *principal.Info) (*SDWANTrafficIngestResp, error) {
	if req == nil || len(req.Records) == 0 {
		return nil, errs.Invalid("流量记录不能为空")
	}
	if len(req.Records) > sdwanTrafficIngestMaxRecords {
		return nil, errs.Invalid(fmt.Sprintf("单次最多上报 %d 条流量记录", sdwanTrafficIngestMaxRecords))
	}
	tenantID := sdwanTenantID(p)

	now := time.Now().UTC()
	rows := make([]*entity.SDWANTrafficRecord, 0, len(req.Records))
	networkIDs := make([]uint64, 0)
	seenNetwork := make(map[uint64]struct{})
	taskIDs := make([]uint64, 0)
	seenTask := make(map[uint64]struct{})

	for i := range req.Records {
		item := &req.Records[i]
		if item.NetworkID == 0 {
			return nil, errs.Invalid(fmt.Sprintf("第 %d 条记录缺少虚拟网络 ID", i+1))
		}
		if _, ok := seenNetwork[item.NetworkID]; !ok {
			seenNetwork[item.NetworkID] = struct{}{}
			networkIDs = append(networkIDs, item.NetworkID)
		}
		if item.TaskID > 0 {
			if _, ok := seenTask[item.TaskID]; !ok {
				seenTask[item.TaskID] = struct{}{}
				taskIDs = append(taskIDs, item.TaskID)
			}
		}
		started := item.StartedAt
		if started.IsZero() {
			started = now
		}
		ended := item.EndedAt
		if ended.IsZero() {
			ended = started
		}
		rows = append(rows, &entity.SDWANTrafficRecord{
			BaseLite: entity.BaseLite{
				ID:         id.Next(),
				CreateTime: now,
			},
			TenantID:  tenantID,
			TaskID:    item.TaskID,
			NetworkID: item.NetworkID,
			NodeID:    item.NodeID,
			Src:       strings.TrimSpace(item.Src),
			Dst:       strings.TrimSpace(item.Dst),
			Protocol:  strings.ToLower(strings.TrimSpace(item.Protocol)),
			SrcPort:   item.SrcPort,
			DstPort:   item.DstPort,
			Bytes:     item.Bytes,
			Packets:   item.Packets,
			App:       strings.TrimSpace(item.App),
			StartedAt: started.UTC(),
			EndedAt:   ended.UTC(),
		})
	}

	// 一次性校验全部涉及的虚拟网络均属于本租户。
	var okNetworks []uint64
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNetwork{}).
		Where("tenant_id = ? AND id IN ?", tenantID, networkIDs).
		Pluck("id", &okNetworks).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	netSet := make(map[uint64]struct{}, len(okNetworks))
	for _, nid := range okNetworks {
		netSet[nid] = struct{}{}
	}
	for _, nid := range networkIDs {
		if _, ok := netSet[nid]; !ok {
			return nil, errs.ErrNetworkNotFound
		}
	}

	// 一次性校验涉及的任务归属，并核对任务网络与记录网络一致。
	if len(taskIDs) > 0 {
		var taskRows []entity.SDWANTrafficTask
		if err := s.Repo.DB.WithContext(ctx).
			Where("tenant_id = ? AND id IN ?", tenantID, taskIDs).
			Find(&taskRows).Error; err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
		taskNet := make(map[uint64]uint64, len(taskRows))
		for _, tr := range taskRows {
			taskNet[tr.ID] = tr.NetworkID
		}
		for _, tid := range taskIDs {
			if _, ok := taskNet[tid]; !ok {
				return nil, errs.ErrTrafficTaskNotFound
			}
		}
		for i := range rows {
			if rows[i].TaskID == 0 {
				continue
			}
			if taskNet[rows[i].TaskID] != rows[i].NetworkID {
				return nil, errs.Invalid(fmt.Sprintf("第 %d 条记录的网络与所属采集任务不一致", i+1))
			}
		}
	}

	if err := s.Repo.DB.WithContext(ctx).CreateInBatches(rows, 100).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	// 刷新任务最近运行时间，便于在列表上观察采集活跃度。
	if len(taskIDs) > 0 {
		_ = s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTrafficTask{}).
			Where("tenant_id = ? AND id IN ?", tenantID, taskIDs).
			Updates(map[string]any{"last_run_at": now}).Error
	}

	return &SDWANTrafficIngestResp{Accepted: len(rows)}, nil
}
