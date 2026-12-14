package service

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/nebula"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件覆盖 WS1-1d Nebula 配置编译与下发：
// 首次编译/指纹去重/版本推进、租户隔离、灯塔与防火墙分支、
// 下发状态机（deliver/ack）与版本冲突保护。

// sdwanConfigMemberFixture 是一套最小可编译环境：
// 一个启用灯塔的网络、一个灯塔绑定、一个 active 成员绑定及其数据面证书。
type sdwanConfigMemberFixture struct {
	svc     *Service
	db      *gorm.DB
	p       *principal.Info
	network *entity.SDWANNetwork
	lhNode  *entity.SDWANNode
	node    *entity.SDWANNode
	binding *entity.SDWANNodeNetwork
}

func newSDWANConfigMemberFixture(t *testing.T, code, cidr, action string) *sdwanConfigMemberFixture {
	t.Helper()
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)

	req := simpleSDWANNetworkReq("net-"+code, code, cidr)
	req.DefaultAction = action
	req.Lighthouse = true
	network := mustCreateSDWANNetwork(t, svc, p, req)

	// 灯塔绑定：非灯塔节点编译时作为发现入口（hosts/静态发现表来源）。
	lhNode := mustCreateSDWANNode(t, svc, p, "SN-"+strings.ToUpper(code)+"-LH")
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", lhNode.ID).
		Update("public_ip", "203.0.113.10").Error; err != nil {
		t.Fatalf("更新灯塔公网 IP 失败: %v", err)
	}
	mustSeedSDWANConfigBinding(t, db, p.TenantID, lhNode.ID, network.ID, sdwanConfigIP(cidr, 1), "lighthouse")

	node := mustCreateSDWANNode(t, svc, p, "SN-"+strings.ToUpper(code)+"-MEM")
	binding := mustSeedSDWANConfigBinding(t, db, p.TenantID, node.ID, network.ID, sdwanConfigIP(cidr, 2), "member")
	mustSeedSDWANConfigCert(t, db, p.TenantID, node.ID, network.ID, "SERIAL-"+code)

	return &sdwanConfigMemberFixture{
		svc:     svc,
		db:      db,
		p:       p,
		network: network,
		lhNode:  lhNode,
		node:    node,
		binding: binding,
	}
}

// reseatSDWANConfigCert 吊销成员现有数据面证书，并按当前绑定 + 附加子网重签。
func reseatSDWANConfigCert(t *testing.T, f *sdwanConfigMemberFixture, extraSubnets []string) {
	t.Helper()
	ctx := context.Background()
	pkiSvc := pki.New(f.db, f.svc.PKIKeyring)
	var old []entity.SDWANCert
	if err := f.db.Where("tenant_id = ? AND node_id = ? AND network_id = ? AND kind = ? AND status = ?",
		f.p.TenantID, f.node.ID, f.network.ID, pki.KindNebula, "issued").Find(&old).Error; err != nil {
		t.Fatalf("查询旧证书失败: %v", err)
	}
	for _, rec := range old {
		if err := pkiSvc.Revoke(ctx, f.p.TenantID, rec.Serial, "test-reseat"); err != nil {
			t.Fatalf("吊销旧证书失败: %v", err)
		}
	}
	networks, err := sdwanCertNetworks(f.binding.VirtualIP, f.network.CIDR, extraSubnets)
	if err != nil {
		t.Fatalf("推导证书网段失败: %v", err)
	}
	ca, err := pkiSvc.EnsureCA(ctx, pki.CARequest{TenantID: f.p.TenantID, NetworkID: f.network.ID, Kind: pki.CAKindECDSA})
	if err != nil {
		t.Fatalf("初始化 CA 失败: %v", err)
	}
	issued, err := pkiSvc.Issue(ctx, pki.IssueRequest{
		TenantID:   f.p.TenantID,
		NetworkID:  f.network.ID,
		CAID:       ca.ID,
		NodeID:     f.node.ID,
		Kind:       pki.KindNebula,
		CommonName: f.node.SN,
		Networks:   networks,
		Groups:     []string{"node"},
	})
	if err != nil {
		t.Fatalf("重签数据面证书失败: %v", err)
	}
	if err := f.db.Model(&entity.SDWANNode{}).Where("id = ?", f.node.ID).
		Update("cert_serial", issued.Cert.Serial).Error; err != nil {
		t.Fatalf("写回节点证书序列号失败: %v", err)
	}
}

// mustSeedSDWANConfigBinding 插入一条 active 节点-网络绑定（可指定角色）。
func mustSeedSDWANConfigBinding(t *testing.T, db *gorm.DB, tenantID, nodeID, networkID uint64, vip, role string) *entity.SDWANNodeNetwork {
	t.Helper()
	now := time.Now()
	binding := &entity.SDWANNodeNetwork{
		Base: entity.Base{
			ID:         id.Next(),
			CreateTime: now,
			UpdateTime: &now,
		},
		TenantID:      tenantID,
		NodeID:        nodeID,
		NetworkID:     networkID,
		VirtualIP:     vip,
		Role:          role,
		Status:        "active",
		ConfigVersion: 0,
	}
	if err := db.Create(binding).Error; err != nil {
		t.Fatalf("创建绑定失败(node=%d role=%s): %v", nodeID, role, err)
	}
	return binding
}

// mustSeedSDWANConfigCert 插入一张已签发的数据面证书（仅需 PEM，测试用明文）。
// mustSeedSDWANConfigCert 为成员节点签发真实的数据面证书（网段与绑定一致）。
// 使用真实 PKI 而非占位 PEM：配置编译会校验证书网段，占位串永远不合格。
func mustSeedSDWANConfigCert(t *testing.T, db *gorm.DB, tenantID, nodeID, networkID uint64, serial string) *entity.SDWANCert {
	t.Helper()
	var node entity.SDWANNode
	if err := db.Where("id = ?", nodeID).Take(&node).Error; err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	var binding entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
		Take(&binding).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}
	var net entity.SDWANNetwork
	if err := db.Where("id = ?", networkID).Take(&net).Error; err != nil {
		t.Fatalf("查询网络失败: %v", err)
	}
	keyring, err := pki.NewKeyring("test-pki-secret")
	if err != nil {
		t.Fatalf("初始化测试密钥环失败: %v", err)
	}
	pkiSvc := pki.New(db, keyring)
	ctx := context.Background()
	ca, err := pkiSvc.EnsureCA(ctx, pki.CARequest{TenantID: tenantID, NetworkID: networkID, Kind: pki.CAKindECDSA})
	if err != nil {
		t.Fatalf("初始化 CA 失败: %v", err)
	}
	networks, err := sdwanCertNetworks(binding.VirtualIP, net.CIDR, nil)
	if err != nil {
		t.Fatalf("推导证书网段失败: %v", err)
	}
	issued, err := pkiSvc.Issue(ctx, pki.IssueRequest{
		TenantID:   tenantID,
		NetworkID:  networkID,
		CAID:       ca.ID,
		NodeID:     nodeID,
		Kind:       pki.KindNebula,
		CommonName: node.SN,
		Networks:   networks,
		Groups:     []string{"node"},
	})
	if err != nil {
		t.Fatalf("签发数据面证书失败: %v", err)
	}
	var cert entity.SDWANCert
	if err := db.Where("tenant_id = ? AND serial = ?", tenantID, issued.Cert.Serial).Take(&cert).Error; err != nil {
		t.Fatalf("查询已签发证书失败: %v", err)
	}
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", nodeID).
		Update("cert_serial", issued.Cert.Serial).Error; err != nil {
		t.Fatalf("写回节点证书序列号失败: %v", err)
	}
	return &cert
}

// sdwanConfigIP 取 CIDR 内指定主机号（仅用于 /24 测试网段）。
func sdwanConfigIP(cidr string, last int) string {
	parts := strings.SplitN(cidr, "/", 2)
	base := strings.SplitN(parts[0], ".", 4)
	base[3] = strconv.Itoa(last)
	return strings.Join(base, ".")
}

// mustCompileSDWANConfig 调用编译并断言成功；rootDir 用跨平台绝对路径。
func mustCompileSDWANConfig(t *testing.T, svc *Service, p *principal.Info, nodeID, networkID uint64) *SDWANConfigBundle {
	t.Helper()
	bundle, err := svc.CompileSDWANNodeConfig(context.Background(), &SDWANConfigCompileReq{
		NodeID:    nodeID,
		NetworkID: networkID,
		RootDir:   filepath.Join(os.TempDir(), "sdwan-test", strconv.FormatUint(networkID, 10)),
	}, p)
	if err != nil {
		t.Fatalf("编译配置失败: %v", err)
	}
	return bundle
}

func TestSDWANConfigCompileFirstAndDedupe(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "cfgone", "10.60.0.0/24", "deny")

	first := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)

	if first.Unchanged {
		t.Fatalf("首次编译不应标记为 unchanged")
	}
	if first.NodeID != f.node.ID || first.NetworkID != f.network.ID {
		t.Fatalf("返回的节点/网络标识不匹配: %+v", first)
	}
	if first.Version != f.binding.ConfigVersion+1 {
		t.Fatalf("期望版本 %d，实际 %d", f.binding.ConfigVersion+1, first.Version)
	}
	if len(first.Fingerprint) != 64 {
		t.Fatalf("指纹长度期望 64，实际 %d", len(first.Fingerprint))
	}
	if _, err := hex.DecodeString(first.Fingerprint); err != nil {
		t.Fatalf("指纹不是合法 hex: %v", err)
	}

	dev := nebula.TunDeviceName(f.network.ID)
	if !strings.Contains(first.Payload, "dev: "+dev) {
		t.Fatalf("payload 缺少 tun dev %q:\n%s", dev, first.Payload)
	}
	if !strings.Contains(first.Payload, f.network.CIDR) {
		t.Fatalf("payload 缺少网络网段路由:\n%s", first.Payload)
	}
	if !strings.Contains(first.Payload, "logging:") {
		t.Fatalf("payload 缺少 logging 段:\n%s", first.Payload)
	}

	var delivery entity.SDWANConfigDelivery
	if err := f.db.Where("id = ? AND tenant_id = ?", first.DeliveryID, f.p.TenantID).
		Take(&delivery).Error; err != nil {
		t.Fatalf("读取下发记录失败: %v", err)
	}
	if delivery.Status != "pending" {
		t.Fatalf("新下发记录状态期望 pending，实际 %s", delivery.Status)
	}
	if delivery.Version != first.Version {
		t.Fatalf("下发记录版本期望 %d，实际 %d", first.Version, delivery.Version)
	}

	second := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)
	if !second.Unchanged {
		t.Fatalf("相同输入重编译应标记为 unchanged")
	}
	if second.DeliveryID != first.DeliveryID || second.Version != first.Version {
		t.Fatalf("去重应复用下发记录: first=%+v second=%+v", first, second)
	}
	if second.Fingerprint != first.Fingerprint {
		t.Fatalf("去重后指纹应一致")
	}

	if n := sdwanCount(t, f.db, &entity.SDWANConfigDelivery{},
		"tenant_id = ? AND node_id = ? AND network_id = ?", f.p.TenantID, f.node.ID, f.network.ID); n != 1 {
		t.Fatalf("去重后下发记录数期望 1，实际 %d", n)
	}
	var fresh entity.SDWANNodeNetwork
	if err := f.db.Where("id = ?", f.binding.ID).Take(&fresh).Error; err != nil {
		t.Fatalf("读取绑定失败: %v", err)
	}
	if fresh.ConfigVersion != first.Version {
		t.Fatalf("去重不应推进配置版本：期望 %d，实际 %d", first.Version, fresh.ConfigVersion)
	}
}

func TestSDWANConfigCompileNewSubnetBumpsVersion(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "cfgtwo", "10.61.0.0/24", "deny")

	first := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)

	subReq := simpleSDWANSubnetReq("cfg-sub-two", "10.61.0.0/25")
	subReq.Published = true
	subnet := mustCreateSDWANSubnet(t, f.svc, f.p, f.network.ID, subReq)
	// 新子网发布后证书需覆盖其网段，否则 Nebula 会拒绝 tun.routes；模拟
	// 管理员重新审批/续期后的新证书。
	reseatSDWANConfigCert(t, f, []string{subnet.CIDR})

	second := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)
	if second.Unchanged {
		t.Fatalf("发布新子网后应产生新配置")
	}
	if second.Version != first.Version+1 {
		t.Fatalf("期望版本 %d，实际 %d", first.Version+1, second.Version)
	}
	if !strings.Contains(second.Payload, "10.61.0.0/25") {
		t.Fatalf("payload 缺少新发布子网网段:\n%s", second.Payload)
	}
	if second.DeliveryID == first.DeliveryID {
		t.Fatalf("新配置应生成新的下发记录")
	}
}

func TestSDWANConfigCompileTenantIsolation(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	// 租户 1 拥有网络；租户 2 的节点试图用租户 1 的网络编译。
	network := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("cfg-iso", "cfgiso", "10.62.0.0/24"))
	node2 := mustCreateSDWANNode(t, svc, p2, "SN-CFG-ISO")

	_, err := svc.CompileSDWANNodeConfig(context.Background(), &SDWANConfigCompileReq{
		NodeID:    node2.ID,
		NetworkID: network.ID,
		RootDir:   filepath.Join(os.TempDir(), "sdwan-test", "iso"),
	}, p2)
	requireSDWANCode(t, err, 70109)
	if n := sdwanCount(t, db, &entity.SDWANConfigDelivery{}, "tenant_id = ?", p2.TenantID); n != 0 {
		t.Fatalf("跨租户编译不应写入租户 2 的下发记录，实际 %d", n)
	}
	if n := sdwanCount(t, db, &entity.SDWANConfigDelivery{}, "tenant_id = ?", p1.TenantID); n != 0 {
		t.Fatalf("跨租户编译不应写入租户 1 的下发记录，实际 %d", n)
	}
}

func TestSDWANConfigCompileRequiresLighthouse(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	network := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("cfg-nolh", "cfgnolh", "10.63.0.0/24"))
	node := mustCreateSDWANNode(t, svc, p, "SN-CFG-NOLH")
	mustSeedSDWANConfigBinding(t, db, p.TenantID, node.ID, network.ID, sdwanConfigIP(network.CIDR, 2), "member")
	mustSeedSDWANConfigCert(t, db, p.TenantID, node.ID, network.ID, "SERIAL-NOLH")

	_, err := svc.CompileSDWANNodeConfig(context.Background(), &SDWANConfigCompileReq{
		NodeID:    node.ID,
		NetworkID: network.ID,
		RootDir:   filepath.Join(os.TempDir(), "sdwan-test", "nolh"),
	}, p)
	requireSDWANMessage(t, err, "灯塔")
}

func TestSDWANConfigCompileRequiresCert(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)
	network := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("cfg-nocert", "cfgnocert", "10.64.0.0/24"))
	lh := mustCreateSDWANNode(t, svc, p, "SN-CFG-NOCERT-LH")
	mustSeedSDWANConfigBinding(t, db, p.TenantID, lh.ID, network.ID, sdwanConfigIP(network.CIDR, 1), "lighthouse")
	node := mustCreateSDWANNode(t, svc, p, "SN-CFG-NOCERT")
	mustSeedSDWANConfigBinding(t, db, p.TenantID, node.ID, network.ID, sdwanConfigIP(network.CIDR, 2), "member")

	_, err := svc.CompileSDWANNodeConfig(context.Background(), &SDWANConfigCompileReq{
		NodeID:    node.ID,
		NetworkID: network.ID,
		RootDir:   filepath.Join(os.TempDir(), "sdwan-test", "nocert"),
	}, p)
	requireSDWANCode(t, err, 70203)
}

func TestSDWANConfigDeliverAndAck(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "cfgack", "10.65.0.0/24", "deny")
	bundle := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)

	delivered, err := f.svc.DeliverSDWANConfig(context.Background(), bundle.DeliveryID, f.p)
	if err != nil {
		t.Fatalf("下发配置失败: %v", err)
	}
	if delivered.Status != "delivered" {
		t.Fatalf("下发后状态期望 delivered，实际 %s", delivered.Status)
	}
	if delivered.DeliveredAt == nil {
		t.Fatalf("下发后 delivered_at 应非空")
	}

	if err := f.svc.AckSDWANConfigDelivery(context.Background(), &SDWANConfigAckReq{
		DeliveryID: bundle.DeliveryID,
		Version:    bundle.Version,
		Success:    true,
	}, f.p); err != nil {
		t.Fatalf("回执失败: %v", err)
	}

	var acked entity.SDWANConfigDelivery
	if err := f.db.Where("id = ?", bundle.DeliveryID).Take(&acked).Error; err != nil {
		t.Fatalf("读取下发记录失败: %v", err)
	}
	if acked.Status != "acked" {
		t.Fatalf("回执后状态期望 acked，实际 %s", acked.Status)
	}
	if acked.AckedAt == nil {
		t.Fatalf("回执后 acked_at 应非空")
	}
	if acked.Error != "" {
		t.Fatalf("成功回执不应保留错误信息: %q", acked.Error)
	}
}

func TestSDWANConfigAckVersionConflictAndIdempotency(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "cfgver", "10.66.0.0/24", "deny")
	bundle := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)

	err := f.svc.AckSDWANConfigDelivery(context.Background(), &SDWANConfigAckReq{
		DeliveryID: bundle.DeliveryID,
		Version:    bundle.Version + 1,
		Success:    true,
	}, f.p)
	requireSDWANCode(t, err, 70601)

	if err := f.svc.AckSDWANConfigDelivery(context.Background(), &SDWANConfigAckReq{
		DeliveryID: bundle.DeliveryID,
		Version:    bundle.Version,
		Success:    true,
	}, f.p); err != nil {
		t.Fatalf("回执失败: %v", err)
	}
	// 重复回执同一版本应幂等。
	if err := f.svc.AckSDWANConfigDelivery(context.Background(), &SDWANConfigAckReq{
		DeliveryID: bundle.DeliveryID,
		Version:    bundle.Version,
		Success:    true,
	}, f.p); err != nil {
		t.Fatalf("重复回执应幂等，实际: %v", err)
	}
}

func TestSDWANConfigCompileLighthouse(t *testing.T) {
	svc, db := newSDWANTestService(t)
	p := sdwanTestPrincipal(1)

	req := simpleSDWANNetworkReq("cfg-lh", "cfglh", "10.67.0.0/24")
	req.Lighthouse = true
	network := mustCreateSDWANNetwork(t, svc, p, req)

	// 两个灯塔节点：一个公网 IP 带端口，一个不带，用来验证 host:port 归一化。
	lh1 := mustCreateSDWANNode(t, svc, p, "SN-CFG-LH1")
	lh2 := mustCreateSDWANNode(t, svc, p, "SN-CFG-LH2")
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", lh1.ID).
		Update("public_ip", "203.0.113.11:4243").Error; err != nil {
		t.Fatalf("更新灯塔 1 公网 IP 失败: %v", err)
	}
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", lh2.ID).
		Update("public_ip", "203.0.113.12").Error; err != nil {
		t.Fatalf("更新灯塔 2 公网 IP 失败: %v", err)
	}
	mustSeedSDWANConfigBinding(t, db, p.TenantID, lh1.ID, network.ID, "10.67.0.1", "lighthouse")
	mustSeedSDWANConfigBinding(t, db, p.TenantID, lh2.ID, network.ID, "10.67.0.2", "lighthouse")
	mustSeedSDWANConfigCert(t, db, p.TenantID, lh1.ID, network.ID, "SERIAL-LH1")

	bundle := mustCompileSDWANConfig(t, svc, p, lh1.ID, network.ID)

	if !strings.Contains(bundle.Payload, "am_lighthouse: true") {
		t.Fatalf("灯塔配置应包含 am_lighthouse: true:\n%s", bundle.Payload)
	}
	// 多网络节点每网络端口独立派生，确认确定性且与 static_host_map 一致。
	port := sdwanNebulaPortForNetwork(network.ID)
	portStr := strconv.Itoa(port)
	if !strings.Contains(bundle.Payload, "port: "+portStr) {
		t.Fatalf("灯塔配置应包含 listen.port %d:\n%s", port, bundle.Payload)
	}
	// 对端灯塔的静态发现：裸 IP 补默认端口，已带端口原样保留。
	if !strings.Contains(bundle.Payload, "10.67.0.2") || !strings.Contains(bundle.Payload, "203.0.113.12:"+portStr) {
		t.Fatalf("static_host_map 缺少对端灯塔裸 IP 归一化项:\n%s", bundle.Payload)
	}
	if strings.Contains(bundle.Payload, "203.0.113.11:4243") {
		t.Fatalf("static_host_map 不应包含自身灯塔:\n%s", bundle.Payload)
	}
}

func TestSDWANConfigFirewallByNetworkAction(t *testing.T) {
	deny := newSDWANConfigMemberFixture(t, "cfgdeny", "10.68.0.0/24", "deny")
	denyBundle := mustCompileSDWANConfig(t, deny.svc, deny.p, deny.node.ID, deny.network.ID)
	if !strings.Contains(denyBundle.Payload, "firewall:") ||
		!strings.Contains(denyBundle.Payload, "inbound_action: drop") {
		t.Fatalf("deny 网络应生成 drop 防火墙:\n%s", denyBundle.Payload)
	}
	if strings.Contains(denyBundle.Payload, "cidr: any") {
		t.Fatalf("deny 网络不应放行任何来源:\n%s", denyBundle.Payload)
	}

	// Nebula 未配置 firewall 时默认 drop-all，allow 网络必须显式下发放行规则，
	// 否则数据面永远不通（回归：Docker 实测 ping 100% 丢包）。
	allow := newSDWANConfigMemberFixture(t, "cfgallow", "10.69.0.0/24", "allow")
	allowBundle := mustCompileSDWANConfig(t, allow.svc, allow.p, allow.node.ID, allow.network.ID)
	if !strings.Contains(allowBundle.Payload, "firewall:") ||
		!strings.Contains(allowBundle.Payload, "inbound_action: drop") ||
		!strings.Contains(allowBundle.Payload, "outbound_action: drop") {
		t.Fatalf("allow 网络必须显式下发 firewall 段:\n%s", allowBundle.Payload)
	}
	if strings.Count(allowBundle.Payload, "proto: any") != 2 ||
		strings.Count(allowBundle.Payload, "cidr: any") != 2 {
		t.Fatalf("allow 网络应在 inbound/outbound 各放行一条 any 规则:\n%s", allowBundle.Payload)
	}
}

// TestSDWANForcedRelayBinding 验证强制中继：只下发指定中继，清除后恢复全部中继（指标 18）。
func TestSDWANForcedRelayBinding(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "force", "10.63.0.0/24", "allow")
	ctx := context.Background()
	if err := f.db.Model(&entity.SDWANNetwork{}).Where("id = ?", f.network.ID).
		Update("relay_enabled", true).Error; err != nil {
		t.Fatalf("启用网络中继失败: %v", err)
	}
	relay1 := mustCreateSDWANNode(t, f.svc, f.p, "SN-FORCE-R1")
	mustSeedSDWANConfigBinding(t, f.db, f.p.TenantID, relay1.ID, f.network.ID, sdwanConfigIP(f.network.CIDR, 3), "relay")
	relay2 := mustCreateSDWANNode(t, f.svc, f.p, "SN-FORCE-R2")
	mustSeedSDWANConfigBinding(t, f.db, f.p.TenantID, relay2.ID, f.network.ID, sdwanConfigIP(f.network.CIDR, 4), "relay")

	// 未绑定时使用全部可用中继。
	all := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)
	if !strings.Contains(all.Payload, sdwanConfigIP(f.network.CIDR, 3)) ||
		!strings.Contains(all.Payload, sdwanConfigIP(f.network.CIDR, 4)) {
		t.Fatalf("默认应下发全部中继:\n%s", all.Payload)
	}

	if err := f.svc.SetSDWANNodeForcedRelay(ctx, f.node.ID, f.network.ID, relay1.ID, f.p); err != nil {
		t.Fatalf("设置强制中继失败: %v", err)
	}
	forced := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)
	if forced.Unchanged {
		t.Fatal("强制中继变更后应产生新配置")
	}
	if !strings.Contains(forced.Payload, sdwanConfigIP(f.network.CIDR, 3)) {
		t.Fatalf("强制中继地址未下发:\n%s", forced.Payload)
	}
	if strings.Contains(forced.Payload, sdwanConfigIP(f.network.CIDR, 4)) {
		t.Fatalf("未指定的中继不应出现:\n%s", forced.Payload)
	}

	if err := f.svc.SetSDWANNodeForcedRelay(ctx, f.node.ID, f.network.ID, 0, f.p); err != nil {
		t.Fatalf("清除强制中继失败: %v", err)
	}
	cleared := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)
	if !strings.Contains(cleared.Payload, sdwanConfigIP(f.network.CIDR, 4)) {
		t.Fatalf("清除后应恢复全部中继:\n%s", cleared.Payload)
	}

	// 指定一个未加入该网络的节点必须被拒绝
	if err := f.svc.SetSDWANNodeForcedRelay(ctx, f.node.ID, f.network.ID, f.lhNode.ID, f.p); err == nil {
		t.Fatal("非 relay 节点不应被接受为强制中继")
	}
}

// TestSDWANEgressRouteCRUDAndCompile 验证出口地址映射的增删与 unsafe_routes 下发（指标 21）。
func TestSDWANEgressRouteCRUDAndCompile(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "egress", "10.64.0.0/24", "allow")
	ctx := context.Background()
	gateway := sdwanConfigIP(f.network.CIDR, 5)

	row, err := f.svc.CreateSDWANEgressRoute(ctx, f.network.ID, &SDWANEgressRouteReq{
		CIDR: "203.0.113.0/24", Nexthop: gateway, Metric: 5, Remark: "互联网出口",
	}, f.p)
	if err != nil {
		t.Fatalf("新增出口映射失败: %v", err)
	}
	if row.Kind != "inet" || !row.Published || row.Policy != "allow" {
		t.Fatalf("出口映射字段不正确: %+v", row)
	}
	list, err := f.svc.ListSDWANEgressRoutes(ctx, f.network.ID, f.p)
	if err != nil || len(list) != 1 {
		t.Fatalf("列表期望 1 条，实际 %d, err=%v", len(list), err)
	}
	out := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)
	if !strings.Contains(out.Payload, "203.0.113.0/24") || !strings.Contains(out.Payload, gateway) {
		t.Fatalf("配置未下发出口映射:\n%s", out.Payload)
	}
	if !strings.Contains(out.Payload, "unsafe_routes") {
		t.Fatalf("配置缺少 unsafe_routes 段:\n%s", out.Payload)
	}

	// 下一跳不在虚拟网络内必须拒绝
	if _, err := f.svc.CreateSDWANEgressRoute(ctx, f.network.ID, &SDWANEgressRouteReq{
		CIDR: "198.51.100.0/24", Nexthop: "10.99.99.99",
	}, f.p); err == nil {
		t.Fatal("网络外的下一跳应被拒绝")
	}

	if err := f.svc.DeleteSDWANEgressRoute(ctx, f.network.ID, row.ID, f.p); err != nil {
		t.Fatalf("删除出口映射失败: %v", err)
	}
	list, _ = f.svc.ListSDWANEgressRoutes(ctx, f.network.ID, f.p)
	if len(list) != 0 {
		t.Fatalf("删除后列表应为空，实际 %d", len(list))
	}
	after := mustCompileSDWANConfig(t, f.svc, f.p, f.node.ID, f.network.ID)
	if strings.Contains(after.Payload, "203.0.113.0/24") {
		t.Fatalf("删除后配置仍含出口映射:\n%s", after.Payload)
	}
}
