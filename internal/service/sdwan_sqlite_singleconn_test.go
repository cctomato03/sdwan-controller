package service

// ---------------------------------------------------------------------------
// SQLite 单连接死锁回归测试
//
// 生产配置（internal/database/open.go）将 SQLite 的 SetMaxOpenConns 设为 1：
// 事务独占唯一连接，事务闭包内任何经 s.Repo.DB 另取连接的查询都会永久死锁。
// 已修复两处：审批链路的 validateSubnetOverlap（改为显式收 tx）、
// DeleteSDWANSubnet 事务内的 loadSDWANNetwork（改为 loadSDWANNetworkTx）。
//
// 既有测试（newSDWANNodeTestService / newSDWANTestService）未设单连接，
// 且审批夹具预先创建子网、预绑定 VIP，绕过了“自动创建默认子网”的死锁路径，
// 因此需要本文件在 MaxOpenConns(1) 下覆盖：
//   (a) 无子网网络的审批 → 自动创建默认子网并签发证书 → claim 成功；
//   (b) 删除子网事务正常返回不挂起。
// ---------------------------------------------------------------------------

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// restrictToSingleConn 把底层连接池上限压到 1，复现生产 SQLite 配置。
func restrictToSingleConn(t *testing.T, db *gorm.DB) {
	t.Helper()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("获取底层连接失败: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
}

// sdwanTestTimeout 返回一个超过 busy_timeout 的超时上下文，
// 把潜在的死锁转成可见的 context deadline 失败而非测试挂起。
func sdwanTestTimeout(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 20*time.Second)
}

// TestSDWANApproveAutoDefaultSubnetSingleConn 覆盖审批时自动创建默认子网的路径：
// 网络下没有子网时，审批须在单连接下完成默认子网创建、VIP 分配与证书签发，
// 且签发的凭据可用于 claim。死锁回归时本测试会以超时失败而非挂起。
func TestSDWANApproveAutoDefaultSubnetSingleConn(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	p1 := sdwanTestPrincipal(1)

	net := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("auto-sub-net", "auto-sub-net", "10.60.0.0/16"))
	token := mustIssueSDWANEnrollToken(t, svc, p1, []uint64{net.ID}, 1)
	submitted := mustSubmitSDWANEnroll(t, svc, token.PlainToken, "auto-sub-node")

	// 关键：不预建子网、不预绑定 VIP，走审批自动创建默认子网的完整链路。
	restrictToSingleConn(t, db)
	ctx, cancel := sdwanTestTimeout(t)
	defer cancel()

	res, err := svc.ApproveSDWANNode(ctx, submitted.Node.ID, &SDWANApproveNodeReq{
		NetworkIDs:   []uint64{net.ID},
		LifetimeDays: 30,
	}, p1)
	if err != nil {
		t.Fatalf("审批节点失败(单连接): %v", err)
	}
	if res.Node == nil || res.Node.Status != "online" {
		t.Fatalf("审批后节点应为 online，实际 %v", res.Node)
	}
	if len(res.Credentials) != 1 {
		t.Fatalf("期望 1 张数据面证书，实际 %d", len(res.Credentials))
	}
	cred := res.Credentials[0]
	for name, val := range map[string]string{
		"certPem":     cred.CertPEM,
		"keyPem":      cred.KeyPEM,
		"caPem":       cred.CAPEM,
		"serial":      cred.Serial,
		"fingerprint": cred.Fingerprint,
		"virtualIp":   cred.VirtualIP,
	} {
		if val == "" {
			t.Fatalf("凭据 %s 不能为空", name)
		}
	}
	if res.Mgmt == nil || res.Mgmt.CertPEM == "" || res.Mgmt.KeyPEM == "" || res.Mgmt.CAPEM == "" {
		t.Fatalf("管理面凭据缺失: %+v", res.Mgmt)
	}

	// 自动创建的默认子网应存在且已发布启用。
	var defSub entity.SDWANSubnet
	if err := db.Where("network_id = ? AND kind = ? AND status = ? AND published = ?",
		net.ID, sdwanSubnetKindDefault, 1, true).Take(&defSub).Error; err != nil {
		t.Fatalf("审批未自动创建默认子网: %v", err)
	}
	prefix, err := netip.ParsePrefix(defSub.CIDR)
	if err != nil {
		t.Fatalf("默认子网 CIDR 非法: %v", err)
	}
	vip, err := netip.ParseAddr(cred.VirtualIP)
	if err != nil {
		t.Fatalf("分配的虚拟 IP 非法: %v", err)
	}
	if !prefix.Contains(vip) {
		t.Fatalf("虚拟 IP %s 未落在自动创建子网 %s 内", cred.VirtualIP, defSub.CIDR)
	}
	if cred.VirtualIP == defSub.Gateway {
		t.Fatalf("虚拟 IP %s 不应占用子网网关 %s", cred.VirtualIP, defSub.Gateway)
	}

	// 单连接下 claim 亦须成功，凭据内容与审批一致。
	claimed, err := svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: token.PlainToken, SN: "auto-sub-node"}, "10.0.0.9")
	if err != nil {
		t.Fatalf("领取入网凭据失败(单连接): %v", err)
	}
	if claimed.AgentToken == "" {
		t.Fatalf("claim 未签发 Agent 令牌")
	}
	if len(claimed.Credentials) != 1 || claimed.Credentials[0].CertPEM == "" || claimed.Credentials[0].VirtualIP != cred.VirtualIP {
		t.Fatalf("claim 凭据与审批不一致: %+v", claimed.Credentials)
	}
	if claimed.Mgmt == nil || claimed.Mgmt.CertPEM == "" {
		t.Fatalf("claim 缺失管理面凭据: %+v", claimed.Mgmt)
	}
}

// TestSDWANDeleteSubnetSingleConn 保证删除子网事务在单连接下正常返回，
// 不因事务内误用 s.Repo.DB 而挂起（回归验证 loadSDWANNetworkTx 修复）。
func TestSDWANDeleteSubnetSingleConn(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	p1 := sdwanTestPrincipal(1)

	net := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("del-sub-net", "del-sub-net", "10.61.0.0/16"))
	sub := mustCreateSDWANSubnet(t, svc, p1, net.ID, simpleSDWANSubnetReq("del-sub", "10.61.1.0/24"))

	restrictToSingleConn(t, db)
	ctx, cancel := sdwanTestTimeout(t)
	defer cancel()

	if err := svc.DeleteSDWANSubnet(ctx, net.ID, sub.ID, p1); err != nil {
		t.Fatalf("删除子网失败(单连接): %v", err)
	}
	list, err := svc.ListSDWANSubnets(ctx, net.ID, p1)
	if err != nil {
		t.Fatalf("读取子网列表失败: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("删除子网后仍剩 %d 条记录", len(list))
	}
}
