package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/nebula"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件覆盖 WS1-1d 配置编译与下发：
//   - CompileSDWANNodeConfig 把网络/子网/节点绑定/证书/路由编译为确定性的
//     Nebula 节点配置，并以指纹去重，避免无意义的重复下发与进程重启；
//   - DeliverSDWANConfig / AckSDWANConfigDelivery 维护下发记录的状态机。
//
// 设计要点：
//   - 编译只读取证书与 CA 的 PEM，不接触私钥（私钥永不离开节点）；
//   - 指纹 = rendered + NUL + CA PEM + NUL + 证书 PEM，输入相同则逐字节一致；
//   - 版本号来自 sdwan_node_network.config_version，由编译事务原子自增，
//     Deliver/Ack 只改下发记录，不回写版本，避免状态机与版本语义耦合。

const (
	// sdwanConfigKindNetwork 数据面配置下发记录的类型。
	sdwanConfigKindNetwork = "network"
	// sdwanNebulaListenPort Nebula 默认监听端口（单网络节点）。
	sdwanNebulaListenPort = 4242
	// sdwanNebulaPortBase / sdwanNebulaPortSpan 多网络节点按网络 ID 派生唯一
	// UDP 监听端口的取值范围 [Base, Base+Span)。指标 14：单节点单网口并行接入
	// 多张虚拟网络，各实例必须绑定不同端口，否则第二个实例因端口冲突启动失败。
	sdwanNebulaPortBase = 20000
	sdwanNebulaPortSpan = 10001
	// sdwanDefaultTunMTU 网络未配置 MTU 时的 tun 默认值。
	sdwanDefaultTunMTU = 1300
	// sdwanConfigErrorMax 下发记录 error 字段长度上限（与列定义一致）。
	sdwanConfigErrorMax = 512
	// sdwanRootDirMax rootDir 长度上限。
	sdwanRootDirMax = 300
)

// sdwanNebulaPortForNetwork 按网络 ID 派生确定性的 UDP 监听端口。
//
// 同一网络在任何节点上都使用同一端口，保证灯塔静态发现表与对端握手一致；
// 不同网络在同一节点上得到不同端口，避免多实例 UDP 端口冲突（指标 14）。
// 取值范围 [sdwanNebulaPortBase, sdwanNebulaPortBase+sdwanNebulaPortSpan)。
func sdwanNebulaPortForNetwork(networkID uint64) int {
	const fnvOffset = 14695981039346656037
	const fnvPrime = 1099511628211
	h := fnvOffset ^ (networkID & 0xffffffff)
	h = (h ^ (networkID >> 32)) * fnvPrime
	h ^= h >> 33
	return sdwanNebulaPortBase + int(h%uint64(sdwanNebulaPortSpan))
}

// SDWANConfigCompileReq 编译节点 Nebula 配置的入参。
type SDWANConfigCompileReq struct {
	NodeID    uint64 `json:"nodeId,string"`
	NetworkID uint64 `json:"networkId,string"`
	RootDir   string `json:"rootDir"` // 节点侧 Nebula 实例目录（绝对路径）
}

// SDWANConfigBundle 编译结果：既有配置内容，也有下发记录标识。
type SDWANConfigBundle struct {
	NodeID      uint64 `json:"nodeId,string"`
	NetworkID   uint64 `json:"networkId,string"`
	DeliveryID  uint64 `json:"deliveryId,string"`
	Version     int64  `json:"version"`
	Fingerprint string `json:"fingerprint"`
	Payload     string `json:"payload"`
	Unchanged   bool   `json:"unchanged"`
}

// CompileSDWANNodeConfig 编译节点在指定虚拟网络上的 Nebula 配置。
//
// 流程：校验入参与节点/绑定状态 → 加载网络与必需材料（CA、数据面证书）
// → 组装 ConfigSpec 并校验渲染 → 计算指纹 → 与最近一次下发去重
// → 无变化直接复用；有变化则原子自增配置版本并写入 pending 下发记录。
func (s *Service) CompileSDWANNodeConfig(ctx context.Context, req *SDWANConfigCompileReq, p *principal.Info) (*SDWANConfigBundle, error) {
	if req == nil || req.NodeID == 0 || req.NetworkID == 0 {
		return nil, errs.Invalid("nodeId 与 networkId 不能为空")
	}
	if err := validateSDWANRootDir(req.RootDir); err != nil {
		return nil, err
	}
	tenantID := sdwanTenantID(p)
	return s.compileSDWANNodeConfig(ctx, tenantID, req.NodeID, req.NetworkID, req.RootDir)
}

// compileSDWANNodeConfig 是配置编译的内部实现，供管理员与 Agent 路径共用。
// 租户与节点标识由调用方完成校验，避免 Agent 路径伪造 principal.Info。
func (s *Service) compileSDWANNodeConfig(ctx context.Context, tenantID, nodeID, networkID uint64, rootDir string) (*SDWANConfigBundle, error) {
	node, err := s.loadSDWANNode(ctx, tenantID, nodeID)
	if err != nil {
		return nil, err
	}
	if node.Status == "blocked" || node.Status == "revoked" {
		return nil, errs.ErrNodeBlocked
	}

	binding, err := s.loadSDWANConfigBinding(ctx, tenantID, nodeID, networkID)
	if err != nil {
		return nil, err
	}

	network, err := s.loadSDWANNetwork(ctx, tenantID, networkID)
	if err != nil {
		return nil, err
	}
	if network.Status != 1 {
		return nil, errs.ErrNetworkDisabled
	}

	ca, err := s.loadSDWANActiveCA(ctx, tenantID, network.ID)
	if err != nil {
		return nil, err
	}
	cert, err := s.loadSDWANDataPlaneCert(ctx, tenantID, nodeID, network.ID)
	if err != nil {
		return nil, err
	}

	spec, tunDev, err := s.buildSDWANConfigSpec(ctx, tenantID, network, binding)
	if err != nil {
		return nil, err
	}

	rendered, err := spec.Render()
	if err != nil {
		return nil, errs.Invalid("Nebula 配置渲染失败: " + err.Error())
	}
	fingerprint := sdwanConfigFingerprint(rendered, ca.CertPEM, cert.CertPEM)
	// 证书网段与配置网段不一致时，Agent 拉取配置会被 Nebula 拒绝启动；
	// 提前给出可诊断的错误，引导重新审批或续期（入网领取路径会自动重签）。
	if expected, expErr := s.sdwanNodeExpectedCertNetworks(ctx, s.Repo.DB, tenantID, network.ID, nodeID); expErr == nil && len(expected) > 0 {
		if sdwanNodeCertNeedsReissue(cert.CertPEM, expected) {
			return nil, errs.ErrCertNetworksOutdated
		}
	}

	latest, found, err := s.latestSDWANConfigDelivery(ctx, tenantID, nodeID, networkID)
	if err != nil {
		return nil, err
	}
	if found && latest.Signature == fingerprint {
		// 配置未变化：不插入新记录、不推进版本；仅补齐早期数据缺失的 tun。
		if strings.TrimSpace(binding.Tun) == "" {
			if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
				Where("id = ? AND tenant_id = ?", binding.ID, tenantID).
				UpdateColumn("tun", tunDev).Error; err != nil {
				return nil, errs.ErrDB.WithErr(err)
			}
		}
		return &SDWANConfigBundle{
			NodeID:      nodeID,
			NetworkID:   networkID,
			DeliveryID:  latest.ID,
			Version:     latest.Version,
			Fingerprint: latest.Signature,
			Payload:     latest.Payload,
			Unchanged:   true,
		}, nil
	}

	bundle := &SDWANConfigBundle{
		NodeID:      nodeID,
		NetworkID:   networkID,
		Fingerprint: fingerprint,
		Payload:     string(rendered),
		Unchanged:   false,
	}
	err = s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		// 版本号与 tun 在同一 UPDATE 内原子推进：并发编译不会读到同一个版本。
		res := tx.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
			Where("id = ? AND tenant_id = ?", binding.ID, tenantID).
			Updates(map[string]any{
				"config_version": gorm.Expr("config_version + 1"),
				"tun":            gorm.Expr("CASE WHEN tun = '' OR tun IS NULL THEN ? ELSE tun END", tunDev),
				"update_time":    now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrNodeNetworkNotFound
		}

		var current entity.SDWANNodeNetwork
		if err := tx.WithContext(ctx).
			Select("config_version").
			Where("id = ? AND tenant_id = ?", binding.ID, tenantID).
			Take(&current).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}

		delivery := &entity.SDWANConfigDelivery{
			BaseLite:  entity.BaseLite{ID: id.Next()},
			TenantID:  tenantID,
			NodeID:    nodeID,
			NetworkID: networkID,
			Version:   current.ConfigVersion,
			Kind:      sdwanConfigKindNetwork,
			Payload:   string(rendered),
			Signature: fingerprint,
			Status:    "pending",
		}
		if err := tx.WithContext(ctx).Create(delivery).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		bundle.DeliveryID = delivery.ID
		bundle.Version = delivery.Version
		return nil
	})
	if err != nil {
		return nil, err
	}
	return bundle, nil
}

// DeliverSDWANConfig 将下发记录标记为已送达（幂等；已 ack 的记录原样返回）。
func (s *Service) DeliverSDWANConfig(ctx context.Context, deliveryID uint64, p *principal.Info) (*entity.SDWANConfigDelivery, error) {
	tenantID := sdwanTenantID(p)
	delivery, err := s.loadSDWANConfigDelivery(ctx, tenantID, deliveryID)
	if err != nil {
		return nil, err
	}
	if delivery.Status == "acked" {
		return delivery, nil
	}
	now := time.Now()
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANConfigDelivery{}).
		Where("id = ? AND tenant_id = ?", deliveryID, tenantID).
		Updates(map[string]any{
			"status":       "delivered",
			"delivered_at": now,
			"error":        "",
			"update_time":  now,
		}).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return s.loadSDWANConfigDelivery(ctx, tenantID, deliveryID)
}

// AckSDWANConfigDelivery 记录节点对下发结果的回执（幂等）。
//
// 版本必须与记录一致，否则视为针对旧/新配置的回执，拒绝以免错乱状态机。
func (s *Service) AckSDWANConfigDelivery(ctx context.Context, req *SDWANConfigAckReq, p *principal.Info) error {
	if req == nil || req.DeliveryID == 0 {
		return errs.Invalid("deliveryId 不能为空")
	}
	tenantID := sdwanTenantID(p)
	delivery, err := s.loadSDWANConfigDelivery(ctx, tenantID, req.DeliveryID)
	if err != nil {
		return err
	}
	return s.applySDWANConfigAck(ctx, delivery, req)
}

// applySDWANConfigAck 把回执写入下发记录，供管理员与 Agent 路径共用。
//
// delivery 已由各调用路径完成租户/节点归属校验；此处仅按 id + tenant_id 更新，
// 避免回执跨租户写入。
func (s *Service) applySDWANConfigAck(ctx context.Context, delivery *entity.SDWANConfigDelivery, req *SDWANConfigAckReq) error {
	if req.Version != delivery.Version {
		return errs.ErrConfigVersion
	}
	if delivery.Status == "acked" {
		return nil
	}

	now := time.Now()
	updates := map[string]any{"update_time": now}
	if req.Success {
		updates["status"] = "acked"
		updates["acked_at"] = now
		updates["error"] = ""
	} else {
		updates["status"] = "failed"
		updates["error"] = sdwanTruncateError(req.Error)
	}
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANConfigDelivery{}).
		Where("id = ? AND tenant_id = ?", delivery.ID, delivery.TenantID).
		Updates(updates).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// PullSDWANAgentConfig Agent 拉取自身节点在指定网络上的配置。
//
// 租户与节点均来自长期令牌主体，不接受请求体指定的节点 ID；拉取会推进
// 下发记录状态（pending/failed → delivered），因此路由使用 POST。
// 即使配置未变化也返回完整 payload，便于 Agent 重启后恢复。
func (s *Service) PullSDWANAgentConfig(ctx context.Context, req *SDWANAgentConfigReq, info *principal.AgentInfo) (*SDWANAgentConfigResult, error) {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}
	if req == nil || req.NetworkID == 0 {
		return nil, errs.Invalid("networkId 不能为空")
	}
	if err := validateSDWANRootDir(req.RootDir); err != nil {
		return nil, err
	}

	bundle, err := s.compileSDWANNodeConfig(ctx, info.TenantID, info.NodeID, req.NetworkID, req.RootDir)
	if err != nil {
		return nil, err
	}

	// 标记送达：只推进属于本节点且尚未回执的记录；failed 允许重新拉取重试。
	now := time.Now()
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANConfigDelivery{}).
		Where("id = ? AND tenant_id = ? AND node_id = ? AND status IN ?",
			bundle.DeliveryID, info.TenantID, info.NodeID, []string{"pending", "failed"}).
		Updates(map[string]any{
			"status":       "delivered",
			"delivered_at": now,
			"error":        "",
			"update_time":  now,
		}).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	delivery, err := s.loadSDWANNodeConfigDelivery(ctx, info.TenantID, info.NodeID, bundle.DeliveryID)
	if err != nil {
		return nil, err
	}
	return &SDWANAgentConfigResult{
		NodeID:      bundle.NodeID,
		NetworkID:   bundle.NetworkID,
		DeliveryID:  bundle.DeliveryID,
		Version:     bundle.Version,
		Fingerprint: bundle.Fingerprint,
		Payload:     bundle.Payload,
		Unchanged:   bundle.Unchanged,
		Status:      delivery.Status,
		ServerTime:  time.Now(),
	}, nil
}

// AckSDWANAgentConfig Agent 回执自身节点的配置下发结果。
//
// 必须按节点维度加载下发记录，避免同一租户下节点 A 回执节点 B 的记录。
func (s *Service) AckSDWANAgentConfig(ctx context.Context, req *SDWANConfigAckReq, info *principal.AgentInfo) error {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return errs.ErrAgentTokenInvalid
	}
	if req == nil || req.DeliveryID == 0 {
		return errs.Invalid("deliveryId 不能为空")
	}
	delivery, err := s.loadSDWANNodeConfigDelivery(ctx, info.TenantID, info.NodeID, req.DeliveryID)
	if err != nil {
		return err
	}
	return s.applySDWANConfigAck(ctx, delivery, req)
}

// ---------------------------------------------------------------------------
// 加载与校验
// ---------------------------------------------------------------------------

// validateSDWANRootDir 校验节点侧实例目录：必须是绝对路径，且不能是根目录。
func validateSDWANRootDir(raw string) error {
	dir := filepath.Clean(raw)
	if !filepath.IsAbs(dir) || dir == "/" || len(dir) == 0 || len(dir) > sdwanRootDirMax ||
		strings.ContainsRune(dir, 0) {
		return errs.Invalid("rootDir 必须是节点侧绝对路径")
	}
	return nil
}

// loadSDWANConfigBinding 加载节点-网络绑定。
func (s *Service) loadSDWANConfigBinding(ctx context.Context, tenantID, nodeID, networkID uint64) (*entity.SDWANNodeNetwork, error) {
	var binding entity.SDWANNodeNetwork
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
		Take(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrNodeNetworkNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if binding.Status == "left" {
		return nil, errs.ErrNodeNetworkNotFound
	}
	if binding.Status != "active" {
		return nil, errs.New(70106, "节点在该虚拟网络尚未激活")
	}
	return &binding, nil
}

// loadSDWANActiveCA 取网络最近一个 active CA。
func (s *Service) loadSDWANActiveCA(ctx context.Context, tenantID, networkID uint64) (*entity.SDWANCA, error) {
	var ca entity.SDWANCA
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND status = ?", tenantID, networkID, "active").
		Order("id DESC").
		Take(&ca).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrCANotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &ca, nil
}

// loadSDWANDataPlaneCert 取节点在该网络最近一张有效数据面证书（只读 PEM，不解密私钥）。
func (s *Service) loadSDWANDataPlaneCert(ctx context.Context, tenantID, nodeID, networkID uint64) (*entity.SDWANCert, error) {
	var cert entity.SDWANCert
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND network_id = ? AND kind = ? AND status = ?",
			tenantID, nodeID, networkID, "nebula", "issued").
		Order("id DESC").
		Take(&cert).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrCertNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &cert, nil
}

// latestSDWANConfigDelivery 取某节点在某网络最近一次数据面下发记录。
func (s *Service) latestSDWANConfigDelivery(ctx context.Context, tenantID, nodeID, networkID uint64) (*entity.SDWANConfigDelivery, bool, error) {
	var delivery entity.SDWANConfigDelivery
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND network_id = ? AND kind = ?",
			tenantID, nodeID, networkID, sdwanConfigKindNetwork).
		Order("version DESC, id DESC").
		Take(&delivery).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errs.ErrDB.WithErr(err)
	}
	return &delivery, true, nil
}

// loadSDWANConfigDelivery 按租户加载下发记录。
func (s *Service) loadSDWANConfigDelivery(ctx context.Context, tenantID, deliveryID uint64) (*entity.SDWANConfigDelivery, error) {
	var delivery entity.SDWANConfigDelivery
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", deliveryID, tenantID).
		Take(&delivery).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrConfigDeliveryNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &delivery, nil
}

// loadSDWANNodeConfigDelivery 按租户 + 节点加载下发记录，供 Agent 路径做归属校验。
func (s *Service) loadSDWANNodeConfigDelivery(ctx context.Context, tenantID, nodeID, deliveryID uint64) (*entity.SDWANConfigDelivery, error) {
	var delivery entity.SDWANConfigDelivery
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ? AND node_id = ?", deliveryID, tenantID, nodeID).
		Take(&delivery).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrConfigDeliveryNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &delivery, nil
}

// ---------------------------------------------------------------------------
// Nebula 配置组装
// ---------------------------------------------------------------------------

// buildSDWANConfigSpec 依据网络、子网、绑定、灯塔/中继与路由组装 ConfigSpec。
// 返回 tun 设备名，供调用方写回绑定记录。
func (s *Service) buildSDWANConfigSpec(ctx context.Context, tenantID uint64, network *entity.SDWANNetwork, binding *entity.SDWANNodeNetwork) (*nebula.ConfigSpec, string, error) {
	tunDev := strings.TrimSpace(binding.Tun)
	if tunDev == "" {
		tunDev = nebula.TunDeviceName(network.ID)
	}
	tunMTU := network.MTU
	if tunMTU == 0 {
		tunMTU = sdwanDefaultTunMTU
	}

	// 子网按节点最小授权过滤：与审批签发/证书协商同口径，避免把其它节点独占的
	// 子网写进 tun.routes 后与证书 networks 不一致。
	subnetCIDRs, err := s.sdwanNodeCertSubnetCIDRs(ctx, s.Repo.DB, tenantID, network.ID, binding.NodeID)
	if err != nil {
		return nil, "", err
	}
	prefixes, networks := sdwanConfigRoutePrefixes(network.CIDR, subnetCIDRs)

	// 证书网段必须覆盖全部 tun.routes，否则 Nebula 启动即报
	// "tun.routes route is not contained within the configured vpn networks"
	// 并进入崩溃循环。按节点最小授权重新推导，与审批签发走同一口径。
	certNetworks, err := sdwanCertNetworks(binding.VirtualIP, network.CIDR, subnetCIDRs)
	if err != nil {
		return nil, "", errs.Invalid("节点虚拟 IP 或子网配置异常，无法签发数据面证书: " + err.Error())
	}
	for _, route := range networks {
		if !sdwanCertCovers(certNetworks, route) {
			return nil, "", errs.Invalid("证书网段未覆盖路由 " + route.String() + "，拒绝下发数据面配置")
		}
	}

	routes := make([]nebula.TunRoute, 0, len(prefixes))
	for _, cidr := range prefixes {
		routes = append(routes, nebula.TunRoute{Route: cidr, MTU: tunMTU})
	}

	amLighthouse := binding.Role == "lighthouse"
	lighthouses, err := s.sdwanConfigLighthouses(ctx, tenantID, network.ID, binding.NodeID)
	if err != nil {
		return nil, "", err
	}
	hosts := make([]string, 0, len(lighthouses))
	for _, lh := range lighthouses {
		hosts = append(hosts, strings.TrimSpace(lh.VirtualIP))
	}
	hosts = sdwanUniqueSorted(hosts)

	if !amLighthouse && len(hosts) == 0 {
		return nil, "", errs.Invalid("该虚拟网络没有可用灯塔节点，无法编译非灯塔节点配置")
	}
	if amLighthouse && !network.Lighthouse {
		return nil, "", errs.Invalid("网络未启用灯塔角色")
	}
	if amLighthouse && strings.TrimSpace(binding.VirtualIP) == "" {
		return nil, "", errs.Invalid("灯塔节点缺少虚拟 IP")
	}

	hostMap, err := s.sdwanConfigStaticHostMap(ctx, tenantID, lighthouses, network.ID)
	if err != nil {
		return nil, "", err
	}

	relay, err := s.sdwanConfigRelay(ctx, tenantID, network, binding)
	if err != nil {
		return nil, "", err
	}

	// firewall 永远显式下发：Nebula 未配置 firewall 时默认 drop-all，
	// 与 DefaultAction=allow 的语义相悖。allow → AnyProto/AnyPort/any CIDR 放行；
	// deny → 由 ACL/安全域策略编译出的放行规则白名单（未命中即丢弃）。
	//
	// 指标 25/26/30：deny-default（零信任）网络必须把策略里的 allow 规则下发到
	// 数据面，否则「允许的访问」也会被全丢弃。allow-default 网络保持全放行
	// （Nebula 防火墙是白名单模型，无法表达「默认放行 + 个别拒绝」）。
	firewall := &nebula.Firewall{
		InboundAction:  "drop",
		OutboundAction: "drop",
	}
	if network.DefaultAction == "allow" {
		anyRule := nebula.FirewallRule{Port: "any", Proto: "any", CIDR: "any"}
		firewall.Inbound = []nebula.FirewallRule{anyRule}
		firewall.Outbound = []nebula.FirewallRule{anyRule}
	} else {
		inRules, outRules, ferr := s.sdwanConfigFirewallByPolicy(ctx, tenantID, network.ID)
		if ferr != nil {
			return nil, "", ferr
		}
		firewall.Inbound = inRules
		firewall.Outbound = outRules
	}

	unsafeRoutes, err := s.sdwanConfigUnsafeRoutes(ctx, tenantID, network.ID, binding.NodeID)
	if err != nil {
		return nil, "", err
	}

	spec := &nebula.ConfigSpec{
		PKI: nebula.PKI{
			CA:   filepath.Join("pki", "ca.crt"),
			Cert: filepath.Join("pki", "host.crt"),
			Key:  filepath.Join("pki", "host.key"),
		},
		StaticHostMap: hostMap,
		Lighthouse: nebula.Lighthouse{
			AmLighthouse: amLighthouse,
			Hosts:        hosts,
		},
		Listen:   nebula.Listen{Host: "0.0.0.0", Port: sdwanNebulaPortForNetwork(network.ID)},
		Relay:    relay,
		Tun:      nebula.Tun{Dev: tunDev, MTU: tunMTU, Routes: routes, UnsafeRoutes: unsafeRoutes},
		Firewall: firewall,
		Logging:  nebula.Logging{Level: "info", Format: "text"},
	}
	if err := spec.ValidateWith(networks); err != nil {
		return nil, "", errs.Invalid("Nebula 配置校验失败: " + err.Error())
	}
	return spec, tunDev, nil
}

// publishedSDWANSubnetCIDRs 查询网络下已发布且启用的子网网段。
func (s *Service) publishedSDWANSubnetCIDRs(ctx context.Context, tenantID, networkID uint64) ([]string, error) {
	var cidrs []string
	err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANSubnet{}).
		Where("tenant_id = ? AND network_id = ? AND published = ? AND status = ?", tenantID, networkID, true, 1).
		Pluck("cidr", &cidrs).Error
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return cidrs, nil
}

// sdwanConfigRoutePrefixes 合并网络网段与子网网段：
// 网络网段固定在前，其余去重后按字典序升序；同时返回用于校验的网段列表。
func sdwanConfigRoutePrefixes(networkCIDR string, subnetCIDRs []string) ([]string, []netip.Prefix) {
	mainCIDR := strings.TrimSpace(networkCIDR)
	rest := make([]string, 0, len(subnetCIDRs))
	for _, raw := range subnetCIDRs {
		cidr := strings.TrimSpace(raw)
		if cidr == "" || cidr == mainCIDR {
			continue
		}
		rest = append(rest, cidr)
	}
	rest = sdwanUniqueSorted(rest)

	prefixes := make([]string, 0, len(rest)+1)
	if mainCIDR != "" {
		prefixes = append(prefixes, mainCIDR)
	}
	prefixes = append(prefixes, rest...)

	networks := make([]netip.Prefix, 0, len(prefixes))
	for _, cidr := range prefixes {
		if prefix, err := netip.ParsePrefix(cidr); err == nil {
			networks = append(networks, prefix.Masked())
		}
	}
	return prefixes, networks
}

// sdwanConfigLighthouses 查询同网络其它 active 灯塔绑定。
func (s *Service) sdwanConfigLighthouses(ctx context.Context, tenantID, networkID, selfNodeID uint64) ([]entity.SDWANNodeNetwork, error) {
	var list []entity.SDWANNodeNetwork
	err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND network_id = ? AND status = ? AND role = ? AND node_id <> ? AND virtual_ip <> ''",
			tenantID, networkID, "active", "lighthouse", selfNodeID).
		Order("virtual_ip ASC").
		Find(&list).Error
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return list, nil
}

// sdwanConfigStaticHostMap 构造 灯塔虚拟 IP → 公网 host:port 的静态发现表。
// port 取本网络派生的监听端口：多网络节点每网络独立端口，对端必须用同一端口握手。
func (s *Service) sdwanConfigStaticHostMap(ctx context.Context, tenantID uint64, lighthouses []entity.SDWANNodeNetwork, networkID uint64) (map[string][]string, error) {
	if len(lighthouses) == 0 {
		return nil, nil
	}
	seen := make(map[uint64]struct{}, len(lighthouses))
	nodeIDs := make([]uint64, 0, len(lighthouses))
	for _, lh := range lighthouses {
		if _, ok := seen[lh.NodeID]; ok {
			continue
		}
		seen[lh.NodeID] = struct{}{}
		nodeIDs = append(nodeIDs, lh.NodeID)
	}
	var nodes []entity.SDWANNode
	if err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND id IN ?", tenantID, nodeIDs).
		Find(&nodes).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	publicByNode := make(map[uint64]string, len(nodes))
	for _, node := range nodes {
		publicByNode[node.ID] = strings.TrimSpace(node.PublicIP)
	}

	hostMap := make(map[string][]string, len(lighthouses))
	for _, lh := range lighthouses {
		vip := strings.TrimSpace(lh.VirtualIP)
		publicIP := publicByNode[lh.NodeID]
		if vip == "" || publicIP == "" {
			continue
		}
		if _, exists := hostMap[vip]; exists {
			continue
		}
		addr := publicIP
		if _, _, err := net.SplitHostPort(publicIP); err != nil {
			addr = net.JoinHostPort(publicIP, strconv.Itoa(sdwanNebulaPortForNetwork(networkID)))
		}
		hostMap[vip] = []string{addr}
	}
	if len(hostMap) == 0 {
		return nil, nil
	}
	return hostMap, nil
}

// sdwanConfigRelay 组装中继配置：本节点为 relay 时声明 am_relay，
// 否则在网络启用中继时下发可用中继列表（为空则不下发 relay 段）。
func (s *Service) sdwanConfigRelay(ctx context.Context, tenantID uint64, network *entity.SDWANNetwork, binding *entity.SDWANNodeNetwork) (*nebula.Relay, error) {
	if binding.Role == "relay" {
		return &nebula.Relay{AmRelay: true}, nil
	}
	if !network.RelayEnabled {
		return nil, nil
	}
	q := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND network_id = ? AND status = ? AND role = ? AND virtual_ip <> ''",
			tenantID, network.ID, "active", "relay")
	// 强制路径绑定（指标 18）：把本节点的通信路径固定到指定中继。
	if forced := sdwanForcedRelayNodeID(binding.Options); forced > 0 {
		q = q.Where("node_id = ?", forced)
	}
	var vips []string
	if err := q.Pluck("virtual_ip", &vips).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	vips = sdwanUniqueSorted(vips)
	if len(vips) == 0 {
		if forced := sdwanForcedRelayNodeID(binding.Options); forced > 0 {
			return nil, errs.Invalid("强制中继节点在该网络中没有可用的中继地址，请检查中继节点状态")
		}
		return nil, nil
	}
	return &nebula.Relay{Relays: vips}, nil
}

// sdwanForcedRelayNodeID 读取绑定 options 中的 forcedRelayNodeId（0 表示未配置）。
func sdwanForcedRelayNodeID(options string) uint64 {
	options = strings.TrimSpace(options)
	if options == "" || options == "null" {
		return 0
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(options), &raw); err != nil {
		return 0
	}
	switch v := raw["forcedRelayNodeId"].(type) {
	case string:
		id, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
		return id
	case float64:
		return uint64(v)
	case json.Number:
		id, _ := strconv.ParseUint(v.String(), 10, 64)
		return id
	}
	return 0
}

// sdwanConfigFirewallByPolicy 把启用的 ACL/安全域/ABAC 策略编译为 Nebula
// 入站/出站放行规则，使端口级 ACL 在数据面逐包强制（指标 25/26/30）。
//
// Nebula 防火墙是白名单模型：未命中任何放行规则即按 default_action（drop）丢弃。
// 因此：
//   - 仅 action=allow 的策略会产生放行规则；deny/reject 策略在 deny-default 网络
//     下由「未命中即丢弃」天然生效，无需（也无法用白名单表达）显式下发。
//   - 方向：对策略的源→目的，出站规则 CIDR=目的、LocalCIDR=源；入站规则
//     CIDR=源、LocalCIDR=目的。
//   - 端口列表「80,443,8000-9000」按逗号拆分为多条规则（Nebula 单条只支持
//     any/单端口/区间）。
//   - NetworkIDs 为空/*/any 视为对本网络生效。
func (s *Service) sdwanConfigFirewallByPolicy(ctx context.Context, tenantID, networkID uint64) (inbound, outbound []nebula.FirewallRule, err error) {
	var rows []entity.SDWANPolicy
	if err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND enabled = ? AND kind IN ?", tenantID, true,
			[]string{policy.KindACL, policy.KindDomain, policy.KindABAC}).
		Order("priority ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, nil, errs.ErrDB.WithErr(err)
	}

	inbound = make([]nebula.FirewallRule, 0, len(rows))
	outbound = make([]nebula.FirewallRule, 0, len(rows))
	for i := range rows {
		p := rows[i]
		if !strings.EqualFold(p.Action, policy.ActionAllow) {
			continue // deny/reject/relay 不产生放行规则
		}
		if !sdwanPolicyAppliesToNetwork(p.NetworkIDs, networkID) {
			continue
		}
		if !sdwanPolicyTimeWindowOpen(p.ValidFrom, p.ValidTo) {
			continue // 带有效期的策略在窗口外不生效
		}
		proto := sdwanPolicyProto(p.Protocol)
		for _, port := range sdwanPolicyPorts(p.Ports) {
			inRule := nebula.FirewallRule{Port: port, Proto: proto}
			if c := strings.TrimSpace(p.SrcCIDR); c != "" {
				inRule.CIDR = c
			} else {
				inRule.CIDR = "any"
			}
			if c := strings.TrimSpace(p.DstCIDR); c != "" {
				inRule.LocalCIDR = c
			}
			outRule := nebula.FirewallRule{Port: port, Proto: proto}
			if c := strings.TrimSpace(p.DstCIDR); c != "" {
				outRule.CIDR = c
			} else {
				outRule.CIDR = "any"
			}
			if c := strings.TrimSpace(p.SrcCIDR); c != "" {
				outRule.LocalCIDR = c
			}
			inbound = append(inbound, inRule)
			outbound = append(outbound, outRule)
		}
	}
	return inbound, outbound, nil
}

// sdwanPolicyAppliesToNetwork 判断策略是否对指定网络生效：
// NetworkIDs 为空 / * / any 表示全网络；否则按逗号分隔的 ID 列表精确匹配。
func sdwanPolicyAppliesToNetwork(raw string, networkID uint64) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" || strings.EqualFold(raw, "any") {
		return true
	}
	for _, part := range strings.Split(raw, ",") {
		if v, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64); err == nil && v == networkID {
			return true
		}
	}
	return false
}

// sdwanPolicyPorts 把端口列表「80,443,8000-9000」拆分为 Nebula 端口 token 列表。
// 空值返回 ["any"]。
func sdwanPolicyPorts(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" || strings.EqualFold(raw, "any") {
		return []string{"any"}
	}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		out = append(out, item)
	}
	if len(out) == 0 {
		return []string{"any"}
	}
	return out
}

// sdwanPolicyProto 归一化协议：空/any → "any"；tcp/udp/icmp 原样；其余 → "any"。
func sdwanPolicyProto(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "tcp", "udp", "icmp":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "any"
	}
}

// sdwanPolicyTimeWindowOpen 判断带有效期的策略当前是否在生效窗口内。
// nil 边界表示无限制。
func sdwanPolicyTimeWindowOpen(from, to *time.Time) bool {
	now := time.Now()
	if from != nil && now.Before(*from) {
		return false
	}
	if to != nil && now.After(*to) {
		return false
	}
	return true
}

// sdwanConfigUnsafeRoutes 把可发布路由编译为 unsafe_routes：
// 同 CIDR 的多个下一跳合并为一条多路径路由，metric 取组内最小值。
func (s *Service) sdwanConfigUnsafeRoutes(ctx context.Context, tenantID, networkID, nodeID uint64) ([]nebula.UnsafeRoute, error) {
	var routes []entity.SDWANRoute
	err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANRoute{}).
		Where(`tenant_id = ? AND network_id = ? AND published = ? AND policy = ? AND kind IN ? AND nexthop <> ''
			AND status NOT IN ? AND (node_id = 0 OR node_id = ?)`,
			tenantID, networkID, true, "allow", []string{"vpn", "inet"},
			[]string{"down", "disabled", "inactive"}, nodeID).
		Find(&routes).Error
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if len(routes) == 0 {
		return nil, nil
	}

	type routeGroup struct {
		gateways []string
		metric   int
	}
	groups := make(map[string]*routeGroup, len(routes))
	for _, route := range routes {
		cidr := strings.TrimSpace(route.CIDR)
		nexthop := strings.TrimSpace(route.Nexthop)
		if cidr == "" || nexthop == "" {
			continue
		}
		group, ok := groups[cidr]
		if !ok {
			group = &routeGroup{metric: route.Metric}
			groups[cidr] = group
		}
		group.gateways = append(group.gateways, nexthop)
		if route.Metric < group.metric {
			group.metric = route.Metric
		}
	}

	cidrs := make([]string, 0, len(groups))
	for cidr := range groups {
		cidrs = append(cidrs, cidr)
	}
	sort.Strings(cidrs)

	out := make([]nebula.UnsafeRoute, 0, len(cidrs))
	for _, cidr := range cidrs {
		group := groups[cidr]
		gateways := sdwanUniqueSorted(group.gateways)
		via := make([]nebula.Gateway, 0, len(gateways))
		for _, gateway := range gateways {
			via = append(via, nebula.Gateway{Gateway: gateway})
		}
		out = append(out, nebula.UnsafeRoute{Route: cidr, Via: via, Metric: group.metric})
	}
	return out, nil
}

// sdwanConfigFingerprint 计算配置指纹：rendered + NUL + CA PEM + NUL + 证书 PEM。
// 不包含私钥，私钥始终留在节点侧。
func sdwanConfigFingerprint(rendered []byte, caPEM, certPEM string) string {
	h := sha256.New()
	h.Write(rendered)
	h.Write([]byte{0})
	h.Write([]byte(caPEM))
	h.Write([]byte{0})
	h.Write([]byte(certPEM))
	return hex.EncodeToString(h.Sum(nil))
}

// sdwanUniqueSorted 去空、去重并按字典序升序返回。
func sdwanUniqueSorted(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// sdwanTruncateError 将回执错误裁剪到列长度上限，且不截断 UTF-8 字符。
func sdwanTruncateError(message string) string {
	message = strings.TrimSpace(message)
	if len(message) <= sdwanConfigErrorMax {
		return message
	}
	cut := message[:sdwanConfigErrorMax]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// SDWANConfigDeliveryQuery 配置下发记录查询参数。
type SDWANConfigDeliveryQuery struct {
	NodeID    uint64 `form:"nodeId"`
	NetworkID uint64 `form:"networkId"`
	Kind      string `form:"kind"`
	Status    string `form:"status"`
	Page      int    `form:"page"`
	PageSize  int    `form:"pageSize"`
}

// ListSDWANConfigDeliveries 分页查询本租户配置下发记录，按 id 倒序。
//
// 与 ListSDWANNetworks 一致，租户条件始终生效，跨租户数据不可见。
func (s *Service) ListSDWANConfigDeliveries(ctx context.Context, q *SDWANConfigDeliveryQuery, p *principal.Info) ([]entity.SDWANConfigDelivery, int64, error) {
	if q == nil {
		q = &SDWANConfigDeliveryQuery{}
	}
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)

	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANConfigDelivery{}).Where("tenant_id = ?", tenantID)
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

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANConfigDelivery, 0, pageSize)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return list, total, nil
}
