package service

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件实现虚拟网络 / 子网生命周期（WS1-1b）。
//
// 关键约束：
//   - 所有查询/写入都带 tenant_id，跨租户访问一律按"不存在"处理，不泄露资源是否存在；
//   - 创建虚拟网络时在同一事务内完成 CA 创建与网络落库，失败整体回滚，避免半成品；
//   - 软删除由 GORM soft_delete 插件负责，列表/详情/唯一性预检查都只看到未删除数据。

const (
	sdwanNetworkKindDefault = "business"
	sdwanSubnetKindDefault  = "virtual"
	sdwanActionDefault      = "deny"

	sdwanDefaultPageSize = 20
	sdwanMaxPageSize     = 200
)

var (
	// sdwanCodePattern 网络编码：小写字母开头，仅含小写字母/数字/连字符。
	sdwanCodePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)

	sdwanNetworkKinds = map[string]struct{}{
		"business":   {},
		"collection": {},
		"simulation": {},
		"evaluation": {},
		"session":    {},
	}
	sdwanSubnetKinds = map[string]struct{}{
		"virtual": {},
		"local":   {},
		"session": {},
	}
	sdwanActions = map[string]struct{}{
		"allow": {},
		"deny":  {},
	}
)

// SDWANNetworkReq 虚拟网络新增/修改入参。
type SDWANNetworkReq struct {
	Name          string `json:"name" binding:"required,max=128"`
	Code          string `json:"code" binding:"required,max=64"`
	Kind          string `json:"kind"` // 默认 business
	CIDR          string `json:"cidr" binding:"required"`
	DomainID      uint64 `json:"domainId,string"`
	CAID          uint64 `json:"caId,string"`   // 0 = 自动创建 CA
	DefaultAction string `json:"defaultAction"` // allow|deny，默认 deny
	RelayEnabled  bool   `json:"relayEnabled"`
	Lighthouse    bool   `json:"lighthouse"`
	MTU           int    `json:"mtu"`
	Status        *int   `json:"status"` // 省略：新建默认启用，更新保持原值；0 停用 / 1 启用
	Options       string `json:"options"`
}

// SDWANSubnetReq 子网新增/修改入参。
type SDWANSubnetReq struct {
	Name      string `json:"name" binding:"required,max=128"`
	CIDR      string `json:"cidr" binding:"required"`
	Gateway   string `json:"gateway"` // 空 = 子网第一个可用主机
	Vlan      int    `json:"vlan"`
	Kind      string `json:"kind"` // 默认 virtual
	AllowInet bool   `json:"allowInet"`
	DNS       string `json:"dns"`
	Status    *int   `json:"status"` // 省略：新建默认启用，更新保持原值；0 停用 / 1 启用
	Published bool   `json:"published"`
}

// CreateSDWANNetwork 创建虚拟网络。
//
// CAID == 0 时在同一数据库事务内自动创建该网络的 ECDSA CA，并把 CA.ID 回写到网络；
// 任一步失败都会回滚，不会留下"有网络无 CA"或"有 CA 无网络"的中间状态。
func (s *Service) CreateSDWANNetwork(ctx context.Context, req *SDWANNetworkReq, p *principal.Info) (*entity.SDWANNetwork, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errs.Invalid("网络名称不能为空")
	}
	if len(name) > 128 {
		return nil, errs.Invalid("网络名称长度不能超过 128")
	}
	code := strings.TrimSpace(req.Code)
	if !sdwanCodePattern.MatchString(code) {
		return nil, errs.Invalid("网络编码格式不正确：需以小写字母开头，仅含小写字母、数字和连字符，长度 2-63")
	}
	kind, err := normalizeNetworkKind(req.Kind)
	if err != nil {
		return nil, err
	}
	cidr, err := parseSDWANIPv4Prefix(req.CIDR, "网络网段")
	if err != nil {
		return nil, err
	}
	action, err := normalizeNetworkAction(req.DefaultAction)
	if err != nil {
		return nil, err
	}
	status, err := sdwanStatusOrDefault(req.Status)
	if err != nil {
		return nil, err
	}
	if err := validateSDWANMTU(req.MTU); err != nil {
		return nil, err
	}

	// 编码租户内唯一：先查（给出友好错误），再依赖数据库唯一索引兜底并发。
	exists, err := sdwanTableHas(ctx, s.Repo.DB, &entity.SDWANNetwork{},
		"tenant_id = ? AND code = ?", tenantID, code)
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if exists {
		return nil, errs.Invalid("网络编码已存在")
	}
	if err := s.validateNetworkCIDROverlap(ctx, tenantID, cidr, 0); err != nil {
		return nil, err
	}

	// 指定 CA：必须存在且属于当前租户；自动 CA：使用 bootstrap 注入的密钥环。
	var keyring *pki.Keyring
	if req.CAID != 0 {
		if err := s.validateSDWANCA(ctx, tenantID, req.CAID); err != nil {
			return nil, err
		}
	} else {
		keyring = s.PKIKeyring
		if keyring == nil {
			return nil, sdwanRuntimeErr("PKI 密钥环")
		}
	}

	now := time.Now()
	net := &entity.SDWANNetwork{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
		},
		TenantID:      tenantID,
		Name:          name,
		Code:          code,
		Kind:          kind,
		CIDR:          cidr.String(),
		DomainID:      req.DomainID,
		CAID:          req.CAID,
		DefaultAction: action,
		RelayEnabled:  req.RelayEnabled,
		Lighthouse:    req.Lighthouse,
		MTU:           req.MTU,
		Status:        status,
		Options:       req.Options,
	}

	err = s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if req.CAID == 0 {
			ca, err := pki.New(tx, keyring).EnsureCA(ctx, pki.CARequest{
				TenantID:  tenantID,
				NetworkID: net.ID,
				Kind:      pki.CAKindECDSA,
				Name:      code + "-ca",
				Subject:   "CN=" + code + ",O=Showye",
				Lifetime:  pki.DefaultCALifetime,
			})
			if err != nil {
				return err
			}
			net.CAID = ca.ID
		}
		return tx.Create(net).Error
	})
	if err != nil {
		var appErr *errs.AppError
		if errors.As(err, &appErr) {
			return nil, appErr
		}
		if isSDWANDuplicateErr(err) {
			return nil, errs.Invalid("网络编码已存在")
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	s.reloadSDWANPolicy(ctx)
	return net, nil
}

// UpdateSDWANNetwork 更新虚拟网络。
//
// Code 与租户不可变；CAID 传 0 表示保持原 CA，传非 0 时会校验归属。
func (s *Service) UpdateSDWANNetwork(ctx context.Context, networkID uint64, req *SDWANNetworkReq, p *principal.Info) (*entity.SDWANNetwork, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	net, err := s.loadSDWANNetwork(ctx, tenantID, networkID)
	if err != nil {
		return nil, err
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errs.Invalid("网络名称不能为空")
	}
	if len(name) > 128 {
		return nil, errs.Invalid("网络名称长度不能超过 128")
	}
	// 编码创建后不可修改；空值视为不修改（兼容部分更新）。
	if req.Code != "" {
		code := strings.TrimSpace(req.Code)
		if code != net.Code {
			return nil, errs.Invalid("网络编码创建后不可修改")
		}
	}
	kind, err := normalizeNetworkKind(req.Kind)
	if err != nil {
		return nil, err
	}
	cidr, err := parseSDWANIPv4Prefix(req.CIDR, "网络网段")
	if err != nil {
		return nil, err
	}
	action, err := normalizeNetworkAction(req.DefaultAction)
	if err != nil {
		return nil, err
	}
	if req.Status != nil {
		if err := validateSDWANStatus(*req.Status); err != nil {
			return nil, err
		}
	}
	if err := validateSDWANMTU(req.MTU); err != nil {
		return nil, err
	}
	if err := s.validateNetworkCIDROverlap(ctx, tenantID, cidr, net.ID); err != nil {
		return nil, err
	}
	// 修改网络网段时，不得让既有子网落到新网段之外，否则破坏"子网必须位于网络内"的不变量。
	if cidr.String() != net.CIDR {
		if err := s.validateNetworkContainsSubnets(ctx, tenantID, net.ID, cidr); err != nil {
			return nil, err
		}
	}

	caID := net.CAID
	if req.CAID != 0 && req.CAID != net.CAID {
		if err := s.validateSDWANCA(ctx, tenantID, req.CAID); err != nil {
			return nil, err
		}
		caID = req.CAID
	}

	now := time.Now()
	updates := map[string]any{
		"name":           name,
		"kind":           kind,
		"cidr":           cidr.String(),
		"domain_id":      req.DomainID,
		"ca_id":          caID,
		"default_action": action,
		"relay_enabled":  req.RelayEnabled,
		"lighthouse":     req.Lighthouse,
		"mtu":            req.MTU,
		"options":        req.Options,
		"update_by":      userID,
		"update_time":    now,
	}
	// 更新时省略 status 表示保持原状态；显式传值才覆盖，避免误停用/误启用。
	if req.Status != nil {
		updates["status"] = *req.Status
	}
	res := s.Repo.DB.WithContext(ctx).
		Model(&entity.SDWANNetwork{}).
		Where("id = ? AND tenant_id = ?", networkID, tenantID).
		Updates(updates)
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrNetworkNotFound
	}
	s.reloadSDWANPolicy(ctx)
	return s.loadSDWANNetwork(ctx, tenantID, networkID)
}

// DeleteSDWANNetwork 删除虚拟网络（软删除）。
//
// 存在子网或仍被节点加入时拒绝删除，避免留下孤儿 CA/子网/IP 分配。
func (s *Service) DeleteSDWANNetwork(ctx context.Context, networkID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var net entity.SDWANNetwork
		err := tx.Where("id = ? AND tenant_id = ?", networkID, tenantID).Take(&net).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errs.ErrNetworkNotFound
		}
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}

		hasSubnet, err := sdwanTableHas(ctx, tx, &entity.SDWANSubnet{},
			"tenant_id = ? AND network_id = ?", tenantID, networkID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if hasSubnet {
			return errs.Invalid("请先删除该虚拟网络下的子网")
		}

		hasNodes, err := sdwanTableHas(ctx, tx, &entity.SDWANNodeNetwork{},
			"tenant_id = ? AND network_id = ?", tenantID, networkID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if hasNodes {
			return errs.ErrNetworkHasNodes
		}

		res := tx.Model(&entity.SDWANNetwork{}).
			Where("id = ? AND tenant_id = ?", networkID, tenantID).
			Updates(map[string]any{
				"deleted":     now.UnixMilli(),
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrNetworkNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.reloadSDWANPolicy(ctx)
	return nil
}

// GetSDWANNetwork 获取虚拟网络详情（严格租户隔离）。
func (s *Service) GetSDWANNetwork(ctx context.Context, networkID uint64, p *principal.Info) (*entity.SDWANNetwork, error) {
	return s.loadSDWANNetwork(ctx, sdwanTenantID(p), networkID)
}

// ListSDWANNetworks 分页查询虚拟网络。
// status 用指针区分「未传」与「传 0」：nil 表示不过滤；显式传值必须是 0/1。
func (s *Service) ListSDWANNetworks(ctx context.Context, keyword string, status *int, page, pageSize int, p *principal.Info) ([]entity.SDWANNetwork, int64, error) {
	tenantID := sdwanTenantID(p)
	page, pageSize = normalizeSDWANPage(page, pageSize)

	tx := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNetwork{}).Where("tenant_id = ?", tenantID)
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		like := "%" + keyword + "%"
		tx = tx.Where("(name LIKE ? OR code LIKE ?)", like, like)
	}
	if status != nil {
		if err := validateSDWANStatus(*status); err != nil {
			return nil, 0, err
		}
		tx = tx.Where("status = ?", *status)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANNetwork, 0, pageSize)
	if err := tx.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}

// CreateSDWANSubnet 在指定虚拟网络下创建子网。
func (s *Service) CreateSDWANSubnet(ctx context.Context, networkID uint64, req *SDWANSubnetReq, p *principal.Info) (*entity.SDWANSubnet, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	net, err := s.loadSDWANNetwork(ctx, tenantID, networkID)
	if err != nil {
		return nil, err
	}
	netPrefix, err := parseSDWANIPv4Prefix(net.CIDR, "网络网段")
	if err != nil {
		return nil, errs.InvalidErr(fmt.Errorf("虚拟网络网段非法: %w", err))
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errs.Invalid("子网名称不能为空")
	}
	if len(name) > 128 {
		return nil, errs.Invalid("子网名称长度不能超过 128")
	}
	prefix, err := parseSDWANIPv4Prefix(req.CIDR, "子网网段")
	if err != nil {
		return nil, err
	}
	if !sdwanPrefixWithin(prefix, netPrefix) {
		return nil, errs.Invalid("子网网段必须位于虚拟网络网段内")
	}
	kind, err := normalizeSubnetKind(req.Kind)
	if err != nil {
		return nil, err
	}
	if req.Status != nil {
		if err := validateSDWANStatus(*req.Status); err != nil {
			return nil, err
		}
	}
	if err := validateSDWANVlan(req.Vlan); err != nil {
		return nil, err
	}
	dns := strings.TrimSpace(req.DNS)
	if len(dns) > 255 {
		return nil, errs.Invalid("DNS 配置长度不能超过 255")
	}
	gateway, err := normalizeSDWANGateway(prefix, req.Gateway)
	if err != nil {
		return nil, err
	}
	if err := s.validateSubnetOverlap(ctx, s.Repo.DB, tenantID, networkID, prefix, 0); err != nil {
		return nil, err
	}

	status, err := sdwanStatusOrDefault(req.Status)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	sub := &entity.SDWANSubnet{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
		},
		TenantID:  tenantID,
		NetworkID: networkID,
		Name:      name,
		CIDR:      prefix.String(),
		Gateway:   gateway,
		Vlan:      req.Vlan,
		Kind:      kind,
		AllowInet: req.AllowInet,
		DNS:       dns,
		Status:    status,
		Published: req.Published,
	}
	if err := s.Repo.DB.WithContext(ctx).Create(sub).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return sub, nil
}

// UpdateSDWANSubnet 更新子网。
//
// networkID 不可变：查询与更新条件都带 network_id，防止把子网"挪"到别的网络。
func (s *Service) UpdateSDWANSubnet(ctx context.Context, networkID, subnetID uint64, req *SDWANSubnetReq, p *principal.Info) (*entity.SDWANSubnet, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	sub, err := s.loadSDWANSubnet(ctx, tenantID, networkID, subnetID)
	if err != nil {
		return nil, err
	}
	net, err := s.loadSDWANNetwork(ctx, tenantID, networkID)
	if err != nil {
		return nil, err
	}
	netPrefix, err := parseSDWANIPv4Prefix(net.CIDR, "网络网段")
	if err != nil {
		return nil, errs.InvalidErr(fmt.Errorf("虚拟网络网段非法: %w", err))
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errs.Invalid("子网名称不能为空")
	}
	if len(name) > 128 {
		return nil, errs.Invalid("子网名称长度不能超过 128")
	}
	prefix, err := parseSDWANIPv4Prefix(req.CIDR, "子网网段")
	if err != nil {
		return nil, err
	}
	if !sdwanPrefixWithin(prefix, netPrefix) {
		return nil, errs.Invalid("子网网段必须位于虚拟网络网段内")
	}
	kind, err := normalizeSubnetKind(req.Kind)
	if err != nil {
		return nil, err
	}
	if req.Status != nil {
		if err := validateSDWANStatus(*req.Status); err != nil {
			return nil, err
		}
	}
	if err := validateSDWANVlan(req.Vlan); err != nil {
		return nil, err
	}
	dns := strings.TrimSpace(req.DNS)
	if len(dns) > 255 {
		return nil, errs.Invalid("DNS 配置长度不能超过 255")
	}
	gateway, err := normalizeSDWANGateway(prefix, req.Gateway)
	if err != nil {
		return nil, err
	}

	cidrChanged := prefix.String() != sub.CIDR
	if cidrChanged {
		allocated, err := sdwanActiveAllocations(ctx, s.Repo.DB, tenantID, subnetID)
		if err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
		if allocated {
			return nil, errs.Invalid("子网存在 IP 分配，不能修改网段")
		}
	}
	if err := s.validateSubnetOverlap(ctx, s.Repo.DB, tenantID, networkID, prefix, subnetID); err != nil {
		return nil, err
	}

	now := time.Now()
	updates := map[string]any{
		"name":        name,
		"cidr":        prefix.String(),
		"gateway":     gateway,
		"vlan":        req.Vlan,
		"kind":        kind,
		"allow_inet":  req.AllowInet,
		"dns":         dns,
		"published":   req.Published,
		"update_by":   userID,
		"update_time": now,
	}
	// 更新时省略 status 表示保持原状态；显式传值才覆盖。
	if req.Status != nil {
		updates["status"] = *req.Status
	}
	res := s.Repo.DB.WithContext(ctx).
		Model(&entity.SDWANSubnet{}).
		Where("id = ? AND network_id = ? AND tenant_id = ?", subnetID, networkID, tenantID).
		Updates(updates)
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, errs.ErrSubnetNotFound
	}
	return s.loadSDWANSubnet(ctx, tenantID, networkID, subnetID)
}

// DeleteSDWANSubnet 删除子网（软删除）。
func (s *Service) DeleteSDWANSubnet(ctx context.Context, networkID, subnetID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sub entity.SDWANSubnet
		err := tx.Where("id = ? AND network_id = ? AND tenant_id = ?", subnetID, networkID, tenantID).
			Take(&sub).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errs.ErrSubnetNotFound
		}
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		// 事务内必须走 tx 连接：SQLite 生产配置 MaxOpenConns=1，
		// 经 s.Repo.DB 另取连接会占住唯一连接而永久死锁。
		if _, err := loadSDWANNetworkTx(ctx, tx, tenantID, networkID); err != nil {
			return err
		}

		allocated, err := sdwanActiveAllocations(ctx, tx, tenantID, subnetID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if allocated {
			return errs.Invalid("子网存在 IP 分配，无法删除")
		}
		used, err := sdwanTableHas(ctx, tx, &entity.SDWANNodeNetwork{},
			"tenant_id = ? AND network_id = ? AND subnet_id = ?", tenantID, networkID, subnetID)
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if used {
			return errs.Invalid("子网仍被节点使用，无法删除")
		}

		res := tx.Model(&entity.SDWANSubnet{}).
			Where("id = ? AND network_id = ? AND tenant_id = ?", subnetID, networkID, tenantID).
			Updates(map[string]any{
				"deleted":     now.UnixMilli(),
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrSubnetNotFound
		}
		return nil
	})
}

// ListSDWANSubnets 查询虚拟网络下的全部子网（严格租户隔离）。
func (s *Service) ListSDWANSubnets(ctx context.Context, networkID uint64, p *principal.Info) ([]entity.SDWANSubnet, error) {
	tenantID := sdwanTenantID(p)
	if _, err := s.loadSDWANNetwork(ctx, tenantID, networkID); err != nil {
		return nil, err
	}
	list := make([]entity.SDWANSubnet, 0)
	if err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ?", tenantID, networkID).
		Order("id ASC").
		Find(&list).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return list, nil
}

// ---------------------------------------------------------------------------
// 内部辅助
// ---------------------------------------------------------------------------

func sdwanTenantID(p *principal.Info) uint64 {
	if p == nil {
		return 0
	}
	return p.TenantID
}

func sdwanUserID(p *principal.Info) uint64 {
	if p == nil {
		return 0
	}
	return p.UserID
}

// loadSDWANNetwork 按租户加载网络；不存在与越权都返回 ErrNetworkNotFound。
func (s *Service) loadSDWANNetwork(ctx context.Context, tenantID, networkID uint64) (*entity.SDWANNetwork, error) {
	var net entity.SDWANNetwork
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", networkID, tenantID).
		Take(&net).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrNetworkNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &net, nil
}

// loadSDWANSubnet 按租户 + 网络加载子网；网络 ID 作为查询条件，天然阻止跨网络操作。
func (s *Service) loadSDWANSubnet(ctx context.Context, tenantID, networkID, subnetID uint64) (*entity.SDWANSubnet, error) {
	var sub entity.SDWANSubnet
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND network_id = ? AND tenant_id = ?", subnetID, networkID, tenantID).
		Take(&sub).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrSubnetNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &sub, nil
}

// validateSDWANCA 校验 CA 存在且属于当前租户。
func (s *Service) validateSDWANCA(ctx context.Context, tenantID, caID uint64) error {
	var ca entity.SDWANCA
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", caID, tenantID).
		Take(&ca).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errs.Invalid("CA 不存在或不属于当前租户")
	}
	if err != nil {
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// validateNetworkCIDROverlap 租户内网络网段不得重叠（excludeID 用于更新时排除自身）。
func (s *Service) validateNetworkCIDROverlap(ctx context.Context, tenantID uint64, prefix netip.Prefix, excludeID uint64) error {
	var rows []entity.SDWANNetwork
	tx := s.Repo.DB.WithContext(ctx).
		Model(&entity.SDWANNetwork{}).
		Select("id", "cidr").
		Where("tenant_id = ?", tenantID)
	if excludeID != 0 {
		tx = tx.Where("id <> ?", excludeID)
	}
	if err := tx.Find(&rows).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	for _, row := range rows {
		other, err := netip.ParsePrefix(strings.TrimSpace(row.CIDR))
		if err != nil || !other.Addr().Is4() {
			continue // 历史脏数据不阻塞本次校验
		}
		other = other.Masked()
		if sdwanPrefixesOverlap(prefix, other) {
			return errs.Invalid("网段与租户内已有虚拟网络重叠")
		}
	}
	return nil
}

// validateNetworkContainsSubnets 网络网段变更时确保所有既有子网仍落在新网段内。
func (s *Service) validateNetworkContainsSubnets(ctx context.Context, tenantID, networkID uint64, prefix netip.Prefix) error {
	var subs []entity.SDWANSubnet
	if err := s.Repo.DB.WithContext(ctx).
		Select("id", "cidr").
		Where("tenant_id = ? AND network_id = ?", tenantID, networkID).
		Find(&subs).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	for _, sub := range subs {
		subPrefix, err := netip.ParsePrefix(strings.TrimSpace(sub.CIDR))
		if err != nil || !subPrefix.Addr().Is4() {
			continue
		}
		if !sdwanPrefixWithin(subPrefix.Masked(), prefix) {
			return errs.Invalid("新网段未包含现有子网，不能修改网络网段")
		}
	}
	return nil
}

// validateSubnetOverlap 同一网络内子网不得重叠（excludeID 用于更新时排除自身）。
//
// db 必须由调用方传入：事务内调用时传 tx，否则会另取连接。SQLite 生产配置
// MaxOpenConns=1，事务占住唯一连接后再经 s.Repo.DB 查询会永久死锁。
func (s *Service) validateSubnetOverlap(ctx context.Context, db *gorm.DB, tenantID, networkID uint64, prefix netip.Prefix, excludeID uint64) error {
	var rows []entity.SDWANSubnet
	tx := db.WithContext(ctx).
		Model(&entity.SDWANSubnet{}).
		Select("id", "cidr").
		Where("tenant_id = ? AND network_id = ?", tenantID, networkID)
	if excludeID != 0 {
		tx = tx.Where("id <> ?", excludeID)
	}
	if err := tx.Find(&rows).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	for _, row := range rows {
		other, err := netip.ParsePrefix(strings.TrimSpace(row.CIDR))
		if err != nil || !other.Addr().Is4() {
			continue
		}
		if sdwanPrefixesOverlap(prefix, other.Masked()) {
			return errs.ErrSubnetOverlap
		}
	}
	return nil
}

// sdwanActiveAllocations 子网是否存在活跃（已分配/预留）IP。
func sdwanActiveAllocations(ctx context.Context, db *gorm.DB, tenantID, subnetID uint64) (bool, error) {
	var count int64
	err := db.WithContext(ctx).
		Model(&entity.SDWANIPAllocation{}).
		Where("tenant_id = ? AND subnet_id = ? AND status IN ?", tenantID, subnetID,
			[]string{"allocated", "reserved"}).
		Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// sdwanTableHas 通用存在性查询，软删除由模型自动过滤。
func sdwanTableHas(ctx context.Context, db *gorm.DB, model any, query string, args ...any) (bool, error) {
	var count int64
	err := db.WithContext(ctx).Model(model).Where(query, args...).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// sdwanRuntimeErr 构造「SDWAN 运行时未初始化」的内部错误。
//
// PKI 密钥环与 IPAM 由 bootstrap 在 SDWAN 启用时构造并注入；测试或
// 非 SDWAN 场景下直接构造 Service 时可能为 nil，此时必须明确报错而不是 panic。
func sdwanRuntimeErr(component string) error {
	return errs.New(errs.ErrInternal.Code, "SDWAN 运行时未初始化："+component+"未注入")
}

func normalizeNetworkKind(raw string) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "" {
		return sdwanNetworkKindDefault, nil
	}
	if _, ok := sdwanNetworkKinds[kind]; !ok {
		return "", errs.Invalid("未知虚拟网络类型: " + raw)
	}
	return kind, nil
}

func normalizeSubnetKind(raw string) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "" {
		return sdwanSubnetKindDefault, nil
	}
	if _, ok := sdwanSubnetKinds[kind]; !ok {
		return "", errs.Invalid("未知子网类型: " + raw)
	}
	return kind, nil
}

func normalizeNetworkAction(raw string) (string, error) {
	action := strings.ToLower(strings.TrimSpace(raw))
	if action == "" {
		return sdwanActionDefault, nil
	}
	if _, ok := sdwanActions[action]; !ok {
		return "", errs.Invalid("默认动作仅支持 allow 或 deny")
	}
	return action, nil
}

func validateSDWANStatus(status int) error {
	if status != 0 && status != 1 {
		return errs.Invalid("状态仅支持 0（停用）或 1（启用）")
	}
	return nil
}

// sdwanStatusOrDefault 解析可选状态：省略时新建默认启用（1），并校验取值。
// 显式传 0 仍表示停用，从而区分"未传"与"传 0"两种语义。
func sdwanStatusOrDefault(status *int) (int, error) {
	v := 1
	if status != nil {
		v = *status
	}
	if err := validateSDWANStatus(v); err != nil {
		return 0, err
	}
	return v, nil
}

func validateSDWANMTU(mtu int) error {
	if mtu == 0 {
		return nil
	}
	if mtu < 500 || mtu > 9000 {
		return errs.Invalid("MTU 必须为 0 或 500-9000")
	}
	return nil
}

func validateSDWANVlan(vlan int) error {
	if vlan < 0 || vlan > 4094 {
		return errs.Invalid("VLAN 必须在 0-4094 之间")
	}
	return nil
}

func normalizeSDWANPage(page, pageSize int) (int, int) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = sdwanDefaultPageSize
	}
	if pageSize > sdwanMaxPageSize {
		pageSize = sdwanMaxPageSize
	}
	return page, pageSize
}

// parseSDWANIPv4Prefix 解析 IPv4 CIDR，掩码限制 8-30，并规范化到网络地址。
func parseSDWANIPv4Prefix(raw, field string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Prefix{}, errs.Invalid(field + "不能为空")
	}
	prefix, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, errs.Invalid(field + "不是合法的 IPv4 网段")
	}
	if !prefix.Addr().Is4() {
		return netip.Prefix{}, errs.Invalid(field + "必须是 IPv4 网段")
	}
	prefix = prefix.Masked()
	if prefix.Bits() < 8 || prefix.Bits() > 30 {
		return netip.Prefix{}, errs.Invalid(field + "掩码长度必须在 8-30 之间")
	}
	return prefix, nil
}

// normalizeSDWANGateway 空网关取子网第一个可用主机；显式网关必须在子网内且不能是网络/广播地址。
func normalizeSDWANGateway(prefix netip.Prefix, raw string) (string, error) {
	first := prefix.Masked().Addr().Next()
	s := strings.TrimSpace(raw)
	if s == "" {
		return first.String(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return "", errs.Invalid("网关必须是合法的 IPv4 地址")
	}
	if !prefix.Contains(addr) {
		return "", errs.Invalid("网关地址必须位于子网内")
	}
	if addr == prefix.Masked().Addr() || addr == sdwanIPv4Broadcast(prefix) {
		return "", errs.Invalid("网关不能是网络地址或广播地址")
	}
	return addr.String(), nil
}

func sdwanIPv4Broadcast(prefix netip.Prefix) netip.Addr {
	addr := prefix.Masked().Addr().As4()
	value := binary.BigEndian.Uint32(addr[:])
	hostBits := 32 - prefix.Bits()
	var mask uint32
	if hostBits > 0 {
		mask = (uint32(1) << uint(hostBits)) - 1
	}
	value |= mask
	var out [4]byte
	binary.BigEndian.PutUint32(out[:], value)
	return netip.AddrFrom4(out)
}

// sdwanPrefixWithin 判断 inner 是否完全落在 outer 内。
func sdwanPrefixWithin(inner, outer netip.Prefix) bool {
	return inner.Bits() >= outer.Bits() && outer.Contains(inner.Masked().Addr())
}

func sdwanPrefixesOverlap(a, b netip.Prefix) bool {
	return a.Contains(b.Masked().Addr()) || b.Contains(a.Masked().Addr())
}

// isSDWANDuplicateErr 识别数据库唯一键冲突（SQLite/MySQL 文案兼容）。
func isSDWANDuplicateErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "duplicated key") ||
		errors.Is(err, gorm.ErrDuplicatedKey)
}
