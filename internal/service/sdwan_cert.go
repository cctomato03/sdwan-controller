package service

import (
	"context"
	"strings"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// SDWANCertQuery 证书列表查询参数。
type SDWANCertQuery struct {
	NodeID    uint64 `form:"nodeId"`
	NetworkID uint64 `form:"networkId"`
	Kind      string `form:"kind"`
	Status    string `form:"status"`
	Keyword   string `form:"keyword"`
	Page      int    `form:"page"`
	PageSize  int    `form:"pageSize"`
}

// ListSDWANCerts 分页查询本租户证书，按 id 倒序。
//
// 与 ListSDWANNetworks 一致，租户条件始终生效，跨租户数据不可见。
func (s *Service) ListSDWANCerts(ctx context.Context, q *SDWANCertQuery, p *principal.Info) ([]entity.SDWANCert, int64, error) {
	if q == nil {
		q = &SDWANCertQuery{}
	}
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)

	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANCert{}).Where("tenant_id = ?", tenantID)
	if q.NodeID > 0 {
		query = query.Where("node_id = ?", q.NodeID)
	}
	if q.NetworkID > 0 {
		query = query.Where("network_id = ?", q.NetworkID)
	}
	if kind := strings.TrimSpace(q.Kind); kind != "" && kind != "all" {
		query = query.Where("kind = ?", kind)
	}
	if status := strings.TrimSpace(q.Status); status != "" && status != "all" {
		query = query.Where("status = ?", status)
	}
	if keyword := strings.TrimSpace(q.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		query = query.Where("(subject LIKE ? OR serial LIKE ? OR fingerprint LIKE ?)", like, like, like)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANCert, 0, pageSize)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}
