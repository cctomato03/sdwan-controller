package service

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// SDWANEgressRouteReq 出口地址映射（指标 21）。
//
// 语义：目标网段(CIDR) 的流量经指定出口节点(VIP) 转发。编译进 Nebula
// unsafe_routes（route=CIDR, via=[VIP]），由出口节点承担实际转发/出口。
type SDWANEgressRouteReq struct {
	CIDR    string `json:"cidr" binding:"required"`
	Nexthop string `json:"nexthop" binding:"required"`
	Metric  int    `json:"metric"`
	Remark  string `json:"remark" binding:"max=255"`
}

// ListSDWANEgressRoutes 列出某网络的出口映射。
func (s *Service) ListSDWANEgressRoutes(ctx context.Context, networkID uint64, p *principal.Info) ([]entity.SDWANRoute, error) {
	tenantID := sdwanTenantID(p)
	if _, err := s.loadSDWANNetwork(ctx, tenantID, networkID); err != nil {
		return nil, err
	}
	var rows []entity.SDWANRoute
	if err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND kind = ?", tenantID, networkID, "inet").
		Order("id ASC").Find(&rows).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return rows, nil
}

// CreateSDWANEgressRoute 新增出口映射并立即参与配置编译。
func (s *Service) CreateSDWANEgressRoute(ctx context.Context, networkID uint64, req *SDWANEgressRouteReq, p *principal.Info) (*entity.SDWANRoute, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	network, err := s.loadSDWANNetwork(ctx, tenantID, networkID)
	if err != nil {
		return nil, err
	}
	prefix, err := parseSDWANIPv4Prefix(req.CIDR, "目标网段")
	if err != nil {
		return nil, err
	}
	nexthop := strings.TrimSpace(req.Nexthop)
	nh, perr := netip.ParseAddr(nexthop)
	if perr != nil || !nh.Is4() {
		return nil, errs.Invalid("出口节点地址必须是合法的 IPv4 地址")
	}
	networkPrefix, nerr := parseSDWANIPv4Prefix(network.CIDR, "虚拟网络网段")
	if nerr != nil {
		return nil, nerr
	}
	if !networkPrefix.Contains(nh) {
		return nil, errs.Invalid("出口节点地址必须属于本虚拟网络网段 " + network.CIDR)
	}
	metric := req.Metric
	if metric <= 0 {
		metric = 10
	}
	now := time.Now()
	row := &entity.SDWANRoute{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			UpdateBy:   userID,
			CreateTime: now,
			UpdateTime: &now,
			Remark:     req.Remark,
		},
		TenantID:  tenantID,
		NetworkID: networkID,
		NodeID:    0, // 全网节点生效
		CIDR:      prefix.String(),
		Kind:      "inet",
		Nexthop:   nh.String(),
		Metric:    metric,
		Published: true,
		Policy:    "allow",
		Status:    "up",
	}
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	// 立即推进该网络所有活跃节点的配置版本，Agent 下一次心跳即拉取新路由。
	s.bumpSDWANPolicyConfigVersions(ctx, tenantID, strconv.FormatUint(networkID, 10))
	return row, nil
}

// DeleteSDWANEgressRoute 删除出口映射。
func (s *Service) DeleteSDWANEgressRoute(ctx context.Context, networkID, routeID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANRoute{}).
		Where("id = ? AND tenant_id = ? AND network_id = ? AND kind = ?", routeID, tenantID, networkID, "inet").
		Updates(map[string]any{
			"deleted":     time.Now().UnixMilli(),
			"update_by":   userID,
			"update_time": time.Now(),
		})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return errs.ErrNotFound
	}
	s.bumpSDWANPolicyConfigVersions(ctx, tenantID, strconv.FormatUint(networkID, 10))
	return nil
}
