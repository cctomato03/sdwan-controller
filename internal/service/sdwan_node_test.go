package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/repository"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/ipam"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件覆盖 WS1-1c 节点准入与证书签发编排：
// 节点 CRUD 与租户隔离、序列号全局唯一、入网令牌安全、Agent 提交幂等、
// 审批签发证书、阻断吊销资产、证书续期。

func newSDWANNodeTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	path := t.TempDir() + "/sdwan-node.db"
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(
		&entity.SDWANNetwork{},
		&entity.SDWANSubnet{},
		&entity.SDWANIPAllocation{},
		&entity.SDWANNode{},
		&entity.SDWANNodeNetwork{},
		&entity.SDWANEnrollmentToken{},
		&entity.SDWANEnrollment{},
		&entity.SDWANNodeToken{},
		&entity.SDWANNodeIdentity{},
		&entity.SDWANCert{},
		&entity.SDWANCA{},
		&entity.SDWANSession{},
		&entity.SDWANTrace{},
		&entity.SDWANDataRecord{},
		// WS4：HA 领导租约、区域与控制器对等体（多级控制器）。
		&entity.SDWANRegion{},
		&entity.SDWANControllerPeer{},
		&entity.SDWANHALease{},
		// WS1-1d：配置下发记录与路由表（数据面编译依赖）。
		&entity.SDWANRoute{},
		&entity.SDWANConfigDelivery{},
		&entity.SDWANPolicy{},
		// 指标 48：实例业务迁移任务。
		&entity.SDWANMigration{},
		// 仓储：型号/仓库/库存/流水。
		&entity.SDWANDeviceModel{},
		&entity.SDWANWarehouse{},
		&entity.SDWANProject{},
		&entity.SDWANInventoryDevice{},
		&entity.SDWANStockMovement{},
		// 指标 38/40：流量采集任务与记录。
		&entity.SDWANTrafficTask{},
		&entity.SDWANTrafficRecord{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	keyring, err := pki.NewKeyring("test-pki-secret")
	if err != nil {
		t.Fatalf("初始化测试密钥环失败: %v", err)
	}
	svc := &Service{
		Repo: &repository.Repo{DB: db},
		Cfg: &config.Config{
			SDWAN: config.SDWAN{PKISecret: "test-pki-secret"},
			JWT:   config.JWT{Secret: "test-jwt-secret"},
		},
		PKIKeyring: keyring,
		IPAM:       ipam.New(db),
	}
	return svc, db
}

// mustCreateSDWANNode 创建一个 pending 节点。
func mustCreateSDWANNode(t *testing.T, svc *Service, p *principal.Info, sn string) *entity.SDWANNode {
	t.Helper()
	node, err := svc.CreateSDWANNode(context.Background(), &SDWANNodeReq{Name: "edge-" + sn, SN: sn}, p)
	if err != nil {
		t.Fatalf("创建节点失败(sn=%s): %v", sn, err)
	}
	return node
}

// mustIssueSDWANEnrollToken 签发一个入网令牌。
func mustIssueSDWANEnrollToken(t *testing.T, svc *Service, p *principal.Info, networkIDs []uint64, maxUses int) *SDWANEnrollmentTokenIssued {
	t.Helper()
	token, err := svc.CreateSDWANEnrollmentToken(context.Background(), &SDWANEnrollmentTokenReq{
		Name:       "token-" + time.Now().Format("150405.000"),
		NetworkIDs: networkIDs,
		Role:       "member",
		MaxUses:    maxUses,
	}, p)
	if err != nil {
		t.Fatalf("签发入网令牌失败: %v", err)
	}
	return token
}

// mustSubmitSDWANEnroll 提交 Agent 入网。
func mustSubmitSDWANEnroll(t *testing.T, svc *Service, plain string, sn string) *SDWANEnrollmentResult {
	t.Helper()
	res, err := svc.SubmitSDWANEnrollment(context.Background(), &SDWANEnrollmentSubmitReq{
		Token:    plain,
		SN:       sn,
		Hostname: "host-" + sn,
		Arch:     "x86_64",
		OS:       "ubuntu",
	}, "10.0.0.1")
	if err != nil {
		t.Fatalf("Agent 入网提交失败(sn=%s): %v", sn, err)
	}
	return res
}

// mustBindSDWANNode 插入节点-网络绑定记录。
func mustBindSDWANNode(t *testing.T, db *gorm.DB, tenantID, nodeID, networkID uint64, vip, status string) *entity.SDWANNodeNetwork {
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
		Role:          "member",
		Status:        status,
		ConfigVersion: 0,
	}
	if err := db.Create(binding).Error; err != nil {
		t.Fatalf("创建节点绑定失败: %v", err)
	}
	return binding
}

// mustSeedSDWANEnrollment 插入一条 Agent 已提交、等待审批的入网记录，
// 模拟节点经 SubmitSDWANEnrollment 入网后再被审批的链路。
func mustSeedSDWANEnrollment(t *testing.T, db *gorm.DB, tenantID, nodeID uint64, sn string) {
	t.Helper()
	now := time.Now()
	row := &entity.SDWANEnrollment{
		Base: entity.Base{
			ID:         id.Next(),
			CreateTime: now,
			UpdateTime: &now,
		},
		TenantID:  tenantID,
		NodeID:    nodeID,
		SN:        sn,
		Stage:     "requested",
		ClientIP:  "10.0.0.1",
		AgentArch: "x86_64",
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("创建入网记录失败: %v", err)
	}
}

// mustCreateApprovedSDWANNode 构造一个已经审批通过、持有数据面/管理证书的在线节点。
func mustCreateApprovedSDWANNode(t *testing.T, svc *Service, db *gorm.DB, p *principal.Info, sn, cidr string) (*entity.SDWANNetwork, *entity.SDWANSubnet, *entity.SDWANNode, *SDWANApproveNodeResult, *SDWANNodeCredential) {
	t.Helper()
	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("approve-net-"+sn, strings.ToLower("net-"+sn), cidr))
	sub := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("approve-sub-"+sn, cidr))
	node := mustCreateSDWANNode(t, svc, p, sn)
	mustSeedSDWANEnrollment(t, db, p.TenantID, node.ID, sn)
	mustBindSDWANNode(t, db, p.TenantID, node.ID, net.ID, firstHostIP(cidr), "joining")

	res, err := svc.ApproveSDWANNode(context.Background(), node.ID, &SDWANApproveNodeReq{
		NetworkIDs:   []uint64{net.ID},
		LifetimeDays: 30,
		Remark:       "测试审批",
	}, p)
	if err != nil {
		t.Fatalf("审批节点失败: %v", err)
	}
	if len(res.Credentials) != 1 {
		t.Fatalf("期望 1 张数据面证书，实际 %d", len(res.Credentials))
	}
	return net, sub, node, res, &res.Credentials[0]
}

// firstHostIP 取 CIDR 的第一个主机地址（用于绑定 VirtualIP）。
func firstHostIP(cidr string) string {
	parts := strings.SplitN(cidr, "/", 2)
	base := strings.SplitN(parts[0], ".", 4)
	base[3] = "1"
	return strings.Join(base, ".")
}

// ---------------------------------------------------------------------------
// 节点 CRUD
// ---------------------------------------------------------------------------

func TestSDWANNodeCRUDAndTenantIsolation(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	node := mustCreateSDWANNode(t, svc, p1, "SN-CRUD-1")
	if node.Status != "pending" {
		t.Fatalf("新节点默认状态应为 pending，实际 %s", node.Status)
	}

	got, err := svc.GetSDWANNode(ctx, node.ID, p1)
	if err != nil || got.SN != "SN-CRUD-1" {
		t.Fatalf("获取节点失败: %v", err)
	}

	// 跨租户一律视为节点不存在。
	if _, err := svc.GetSDWANNode(ctx, node.ID, p2); err == nil {
		t.Fatal("跨租户获取节点未报错")
	} else {
		requireSDWANCode(t, err, 70101)
	}
	if _, err := svc.UpdateSDWANNode(ctx, node.ID, &SDWANNodeReq{SN: "SN-CRUD-1", Name: "hacked"}, p2); err == nil {
		t.Fatal("跨租户更新节点未报错")
	} else {
		requireSDWANCode(t, err, 70101)
	}

	nodes, total, err := svc.ListSDWANNodes(ctx, "", "", 1, 20, p2)
	if err != nil || total != 0 || len(nodes) != 0 {
		t.Fatalf("其它租户不应看到节点: total=%d len=%d err=%v", total, len(nodes), err)
	}

	updated, err := svc.UpdateSDWANNode(ctx, node.ID, &SDWANNodeReq{SN: "SN-CRUD-1", Name: "edge-1b", Hostname: "h1"}, p1)
	if err != nil {
		t.Fatalf("更新节点失败: %v", err)
	}
	if updated.Name != "edge-1b" || updated.Hostname != "h1" {
		t.Fatalf("更新未生效: %+v", updated)
	}

	if err := svc.DeleteSDWANNode(ctx, node.ID, p1); err != nil {
		t.Fatalf("删除节点失败: %v", err)
	}
	if _, err := svc.GetSDWANNode(ctx, node.ID, p1); err == nil {
		t.Fatal("删除后仍能获取节点")
	}
	if n := sdwanCount(t, db, &entity.SDWANNode{}, "id = ?", node.ID); n != 0 {
		t.Fatalf("默认作用域仍能看到已删除节点: %d", n)
	}
	if n := sdwanCount(t, db.Unscoped(), &entity.SDWANNode{}, "id = ?", node.ID); n != 1 {
		t.Fatalf("软删除应保留记录: %d", n)
	}
}

func TestSDWANNodeSNConflictGlobal(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	mustCreateSDWANNode(t, svc, p1, "SN-GLOBAL")

	// 不同租户使用相同 SN 必须冲突，且不泄漏其它租户信息。
	_, err := svc.CreateSDWANNode(ctx, &SDWANNodeReq{SN: "SN-GLOBAL"}, p2)
	requireSDWANMessage(t, err, "序列号已存在")
	// 同租户重复 SN 同样冲突。
	_, err = svc.CreateSDWANNode(ctx, &SDWANNodeReq{SN: "SN-GLOBAL"}, p1)
	requireSDWANMessage(t, err, "序列号已存在")

	// 软删除后 SN 仍占用唯一索引，其它租户也不能复用。
	mustCreateSDWANNode(t, svc, p2, "SN-GLOBAL-2")
	var p1Node entity.SDWANNode
	if err := svc.Repo.DB.Where("tenant_id = ? AND sn = ?", p1.TenantID, "SN-GLOBAL").Take(&p1Node).Error; err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if err := svc.DeleteSDWANNode(ctx, p1Node.ID, p1); err != nil {
		t.Fatalf("删除节点失败: %v", err)
	}
	_, err = svc.CreateSDWANNode(ctx, &SDWANNodeReq{SN: "SN-GLOBAL"}, p2)
	requireSDWANMessage(t, err, "序列号已存在")
}

func TestSDWANNodePaginationAndDeleteGuards(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	var created []uint64
	for _, sn := range []string{"SN-PAGE-A", "SN-PAGE-B", "SN-PAGE-C"} {
		n := mustCreateSDWANNode(t, svc, p1, sn)
		created = append(created, n.ID)
	}
	mustCreateSDWANNode(t, svc, p2, "SN-PAGE-OTHER")

	nodes, total, err := svc.ListSDWANNodes(ctx, "", "", 1, 2, p1)
	if err != nil || total != 3 || len(nodes) != 2 {
		t.Fatalf("分页异常: total=%d len=%d err=%v", total, len(nodes), err)
	}
	if nodes[0].ID <= nodes[1].ID {
		t.Fatalf("列表应按 id 倒序: %v", nodes)
	}
	maxID := created[len(created)-1]
	if nodes[0].ID != maxID {
		t.Fatalf("首页首条应为最新节点: %d", nodes[0].ID)
	}
	page2, total2, err := svc.ListSDWANNodes(ctx, "", "", 2, 2, p1)
	if err != nil || total2 != 3 || len(page2) != 1 {
		t.Fatalf("第二页异常: total=%d len=%d err=%v", total2, len(page2), err)
	}

	if _, _, err := svc.ListSDWANNodes(ctx, "PAGE-B", "", 1, 20, p1); err != nil {
		t.Fatalf("关键字查询失败: %v", err)
	} else if _, total, _ := svc.ListSDWANNodes(ctx, "PAGE-B", "", 1, 20, p1); total != 1 {
		t.Fatalf("关键字过滤异常: total=%d", total)
	}
	if _, total, err := svc.ListSDWANNodes(ctx, "", "pending", 1, 20, p1); err != nil || total != 3 {
		t.Fatalf("状态过滤异常: total=%d err=%v", total, err)
	}
	if _, _, err := svc.ListSDWANNodes(ctx, "", "bogus", 1, 20, p1); err == nil {
		t.Fatal("非法状态应报错")
	} else {
		requireSDWANMessage(t, err, "状态不合法")
	}

	// 仍有在线绑定的节点不允许删除。
	guarded := mustCreateSDWANNode(t, svc, p1, "SN-GUARD-A")
	mustBindSDWANNode(t, db, p1.TenantID, guarded.ID, 999, "", "active")
	err = svc.DeleteSDWANNode(ctx, guarded.ID, p1)
	requireSDWANMessage(t, err, "在线")
	db.Model(&entity.SDWANNodeNetwork{}).Where("node_id = ?", guarded.ID).Update("status", "left")

	// 仍有未释放分配的节点不允许删除。
	guarded2 := mustCreateSDWANNode(t, svc, p1, "SN-GUARD-B")
	now := time.Now()
	if err := db.Create(&entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now},
		TenantID:    p1.TenantID,
		NetworkID:   999,
		SubnetID:    888,
		NodeID:      guarded2.ID,
		IP:          "10.9.0.5",
		Status:      "allocated",
		AllocatedAt: now,
	}).Error; err != nil {
		t.Fatalf("创建分配失败: %v", err)
	}
	err = svc.DeleteSDWANNode(ctx, guarded2.ID, p1)
	requireSDWANMessage(t, err, "未释放")
	db.Model(&entity.SDWANIPAllocation{}).Where("node_id = ?", guarded2.ID).Update("status", "released")
	if err := svc.DeleteSDWANNode(ctx, guarded2.ID, p1); err != nil {
		t.Fatalf("清理后删除节点失败: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 入网令牌
// ---------------------------------------------------------------------------

func TestSDWANTokenLifecycleAndSecurity(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	net := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("token-net", "token-net", "10.20.0.0/24"))

	issued, err := svc.CreateSDWANEnrollmentToken(ctx, &SDWANEnrollmentTokenReq{
		Name:           "edge-token",
		NetworkIDs:     []uint64{net.ID},
		Role:           "member",
		MaxUses:        2,
		ExpiresInHours: 1,
	}, p1)
	if err != nil {
		t.Fatalf("签发令牌失败: %v", err)
	}
	plain := issued.PlainToken
	if len(plain) != 64 {
		t.Fatalf("令牌应为 32 字节 hex（64 字符），实际 %d", len(plain))
	}
	if issued.Token.TokenHash == plain {
		t.Fatal("数据库不应保存令牌明文")
	}
	if issued.Token.TokenHash != sdwanTokenHash(plain) {
		t.Fatal("存储的哈希与 SHA-256 不一致")
	}
	if issued.Token.TokenHint != plain[len(plain)-6:] {
		t.Fatalf("提示位应为末 6 位: %s", issued.Token.TokenHint)
	}
	if issued.Token.Status != "active" || issued.Token.MaxUses != 2 || issued.Token.UsedCount != 0 {
		t.Fatalf("令牌初始字段异常: %+v", issued.Token)
	}

	tokens, total, err := svc.ListSDWANEnrollmentTokens(ctx, 1, 20, p1)
	if err != nil || total != 1 || len(tokens) != 1 {
		t.Fatalf("令牌列表异常: total=%d len=%d err=%v", total, len(tokens), err)
	}

	// 参数校验。
	if _, err := svc.CreateSDWANEnrollmentToken(ctx, &SDWANEnrollmentTokenReq{MaxUses: 1001}, p1); err == nil {
		t.Fatal("超出最大使用次数应报错")
	} else {
		requireSDWANMessage(t, err, "最大使用次数")
	}
	if _, err := svc.CreateSDWANEnrollmentToken(ctx, &SDWANEnrollmentTokenReq{ExpiresInHours: 24 * 31}, p1); err == nil {
		t.Fatal("超出最长有效期应报错")
	} else {
		requireSDWANMessage(t, err, "有效期")
	}
	// 绑定其它租户网络应被拒绝。
	net2 := mustCreateSDWANNetwork(t, svc, p2, simpleSDWANNetworkReq("token-net-2", "token-net-2", "10.21.0.0/24"))
	_, err = svc.CreateSDWANEnrollmentToken(ctx, &SDWANEnrollmentTokenReq{NetworkIDs: []uint64{net2.ID}}, p1)
	requireSDWANCode(t, err, 70001)

	// 吊销：幂等。
	if err := svc.RevokeSDWANEnrollmentToken(ctx, issued.Token.ID, p1); err != nil {
		t.Fatalf("吊销令牌失败: %v", err)
	}
	var revokedRow entity.SDWANEnrollmentToken
	if err := db.Where("id = ?", issued.Token.ID).Take(&revokedRow).Error; err != nil {
		t.Fatalf("查询令牌状态失败: %v", err)
	}
	if revokedRow.Status != "revoked" {
		t.Fatalf("令牌应为 revoked，实际 %s", revokedRow.Status)
	}
	if err := svc.RevokeSDWANEnrollmentToken(ctx, issued.Token.ID, p1); err != nil {
		t.Fatalf("重复吊销应幂等: %v", err)
	}

	// 三种失效令牌：吊销 / 过期 / 耗尽。
	now := time.Now()
	expiredPlain := "expired-token-plaintext-0001"
	expiredToken := &entity.SDWANEnrollmentToken{
		Base:      entity.Base{ID: id.Next(), CreateTime: now},
		TenantID:  p1.TenantID,
		TokenHash: sdwanTokenHash(expiredPlain),
		TokenHint: "0001",
		Role:      "member",
		MaxUses:   1,
		ExpiresAt: &now,
		Status:    "active",
	}
	expiredToken.ExpiresAt = func() *time.Time { v := now.Add(-time.Hour); return &v }()
	exhaustedPlain := "exhausted-token-plaintext-0002"
	exhaustedToken := &entity.SDWANEnrollmentToken{
		Base:      entity.Base{ID: id.Next(), CreateTime: now},
		TenantID:  p1.TenantID,
		TokenHash: sdwanTokenHash(exhaustedPlain),
		TokenHint: "0002",
		Role:      "member",
		MaxUses:   1,
		UsedCount: 1,
		Status:    "exhausted",
	}
	revokedPlain := "revoked-token-plaintext-0003"
	revokedToken := &entity.SDWANEnrollmentToken{
		Base:      entity.Base{ID: id.Next(), CreateTime: now},
		TenantID:  p1.TenantID,
		TokenHash: sdwanTokenHash(revokedPlain),
		TokenHint: "0003",
		Role:      "member",
		MaxUses:   3,
		Status:    "revoked",
	}
	for _, tk := range []*entity.SDWANEnrollmentToken{expiredToken, exhaustedToken, revokedToken} {
		if err := db.Create(tk).Error; err != nil {
			t.Fatalf("插入测试令牌失败: %v", err)
		}
	}

	submit := func(plain, sn string) error {
		_, err := svc.SubmitSDWANEnrollment(ctx, &SDWANEnrollmentSubmitReq{Token: plain, SN: sn}, "1.2.3.4")
		return err
	}
	requireSDWANCode(t, submit(expiredPlain, "SN-TOK-EXPIRED"), 70105)
	requireSDWANCode(t, submit(exhaustedPlain, "SN-TOK-EXHAUSTED"), 70105)
	requireSDWANCode(t, submit(revokedPlain, "SN-TOK-REVOKED"), 70105)
	requireSDWANCode(t, submit("definitely-not-a-token", "SN-TOK-NONE"), 70104)

	// 已耗尽 / 已过期的令牌不允许吊销（没有可回收额度）。
	requireSDWANCode(t, svc.RevokeSDWANEnrollmentToken(ctx, exhaustedToken.ID, p1), 70106)
	requireSDWANCode(t, svc.RevokeSDWANEnrollmentToken(ctx, expiredToken.ID, p1), 70106)

	// 跨租户吊销视为令牌无效。
	requireSDWANCode(t, svc.RevokeSDWANEnrollmentToken(ctx, issued.Token.ID, p2), 70104)
}

// ---------------------------------------------------------------------------
// Agent 提交
// ---------------------------------------------------------------------------

func TestSDWANEnrollSubmitIdempotency(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	token := mustIssueSDWANEnrollToken(t, svc, p1, nil, 1)
	first := mustSubmitSDWANEnroll(t, svc, token.PlainToken, "SN-SUB-1")
	if first.Node.Status != "pending" {
		t.Fatalf("入网节点应为 pending，实际 %s", first.Node.Status)
	}
	if first.Enrollment.Stage != "requested" || first.Enrollment.ClientIP != "10.0.0.1" {
		t.Fatalf("入网记录字段异常: %+v", first.Enrollment)
	}

	var tok entity.SDWANEnrollmentToken
	if err := db.Where("id = ?", token.Token.ID).Take(&tok).Error; err != nil {
		t.Fatalf("查询令牌失败: %v", err)
	}
	if tok.UsedCount != 1 || tok.Status != "exhausted" {
		t.Fatalf("令牌计数/状态异常: used=%d status=%s", tok.UsedCount, tok.Status)
	}

	// 幂等：同一令牌 + 同一 SN 重复提交返回相同节点与记录，且不再扣减次数。
	replay := mustSubmitSDWANEnroll(t, svc, token.PlainToken, "SN-SUB-1")
	if replay.Node.ID != first.Node.ID || replay.Enrollment.ID != first.Enrollment.ID {
		t.Fatalf("重复提交未保持幂等: node=%d/%d enroll=%d/%d",
			replay.Node.ID, first.Node.ID, replay.Enrollment.ID, first.Enrollment.ID)
	}
	db.Where("id = ?", token.Token.ID).Take(&tok)
	if tok.UsedCount != 1 {
		t.Fatalf("幂等重试不应扣减次数，实际 %d", tok.UsedCount)
	}

	// 同一耗尽令牌换 SN 提交必须失败。
	_, err := svc.SubmitSDWANEnrollment(ctx, &SDWANEnrollmentSubmitReq{Token: token.PlainToken, SN: "SN-SUB-2"}, "10.0.0.1")
	requireSDWANCode(t, err, 70105)

	// 阻断节点不允许重新入网。
	blocked := mustCreateSDWANNode(t, svc, p1, "SN-SUB-BLOCK")
	if err := svc.BlockSDWANNode(ctx, blocked.ID, "测试阻断", p1); err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	fresh := mustIssueSDWANEnrollToken(t, svc, p1, nil, 1)
	_, err = svc.SubmitSDWANEnrollment(ctx, &SDWANEnrollmentSubmitReq{Token: fresh.PlainToken, SN: "SN-SUB-BLOCK"}, "10.0.0.1")
	requireSDWANCode(t, err, 70103)
}

// ---------------------------------------------------------------------------
// 审批签发
// ---------------------------------------------------------------------------

func TestSDWANEnrollApproveIssuesCredentials(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	net, _, node, _, cred := mustCreateApprovedSDWANNode(t, svc, db, p1, "SN-APPROVE", "10.30.0.0/24")
	_ = net

	// 返回的证书材料。数据面走 Nebula 自有证书格式（NEBULA CERTIFICATE）。
	if !strings.Contains(cred.CertPEM, "BEGIN NEBULA CERTIFICATE") {
		t.Fatal("数据面证书 PEM 缺失")
	}
	if !strings.Contains(cred.KeyPEM, "PRIVATE KEY") {
		t.Fatal("数据面私钥缺失")
	}
	if !strings.Contains(cred.CAPEM, "BEGIN NEBULA CERTIFICATE") {
		t.Fatal("CA 证书缺失")
	}
	if cred.Serial == "" || cred.Fingerprint == "" {
		t.Fatal("序列号/指纹缺失")
	}

	// 数据库落库校验。
	var certs []entity.SDWANCert
	if err := db.Where("tenant_id = ? AND node_id = ?", p1.TenantID, node.ID).Find(&certs).Error; err != nil {
		t.Fatalf("查询证书失败: %v", err)
	}
	if len(certs) != 2 {
		t.Fatalf("期望数据面+管理两张证书，实际 %d", len(certs))
	}
	var nebula, mgmt int
	for _, c := range certs {
		switch c.Kind {
		case pki.KindNebula:
			nebula++
			if c.Serial != cred.Serial {
				t.Fatal("数据面证书序列号与返回不一致")
			}
		case pki.KindMgmt:
			mgmt++
		}
	}
	if nebula != 1 || mgmt != 1 {
		t.Fatalf("证书类型分布异常: nebula=%d mgmt=%d", nebula, mgmt)
	}
	if n := sdwanCount(t, db, &entity.SDWANNodeIdentity{}, "tenant_id = ? AND node_id = ? AND kind = ? AND status = ?",
		p1.TenantID, node.ID, pki.CAKindECDSA, "active"); n != 1 {
		t.Fatalf("节点身份记录应为 1，实际 %d", n)
	}

	// 节点与入网状态推进。
	fresh, err := svc.GetSDWANNode(ctx, node.ID, p1)
	if err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if fresh.Status != "online" || fresh.CertSerial != cred.Serial || fresh.EnrolledAt == nil {
		t.Fatalf("节点未进入在线态: %+v", fresh)
	}
	var enrollment entity.SDWANEnrollment
	if err := db.Where("tenant_id = ? AND node_id = ?", p1.TenantID, node.ID).Order("id DESC").Take(&enrollment).Error; err != nil {
		t.Fatalf("查询入网记录失败: %v", err)
	}
	if enrollment.Stage != "ready" || enrollment.CompletedAt == nil {
		t.Fatalf("入网记录未推进: %+v", enrollment)
	}
	var binding entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", p1.TenantID, node.ID, net.ID).Take(&binding).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}
	if binding.Status != "active" || binding.ConfigVersion < 1 {
		t.Fatalf("绑定未激活: %+v", binding)
	}

	// 重复审批必须失败且不重复签发。
	before := sdwanCount(t, db, &entity.SDWANCert{}, "tenant_id = ? AND node_id = ?", p1.TenantID, node.ID)
	_, err = svc.ApproveSDWANNode(ctx, node.ID, &SDWANApproveNodeReq{NetworkIDs: []uint64{net.ID}}, p1)
	requireSDWANCode(t, err, 70106)
	if after := sdwanCount(t, db, &entity.SDWANCert{}, "tenant_id = ? AND node_id = ?", p1.TenantID, node.ID); after != before {
		t.Fatalf("重复审批产生了新证书: %d -> %d", before, after)
	}

	// 跨租户审批视为节点不存在。
	other := mustCreateSDWANNode(t, svc, p2, "SN-APPROVE-OTHER")
	mustBindSDWANNode(t, db, p2.TenantID, other.ID, net.ID, "", "joining")
	_, err = svc.ApproveSDWANNode(ctx, other.ID, &SDWANApproveNodeReq{NetworkIDs: []uint64{net.ID}}, p1)
	requireSDWANCode(t, err, 70101)

	// 无虚拟 IP 时：跳过数据面签发并记录备注，仍签发管理证书。
	noVIP := mustCreateSDWANNode(t, svc, p1, "SN-NOVIP")
	mustBindSDWANNode(t, db, p1.TenantID, noVIP.ID, net.ID, "", "joining")
	resNoVIP, err := svc.ApproveSDWANNode(ctx, noVIP.ID, &SDWANApproveNodeReq{NetworkIDs: []uint64{net.ID}}, p1)
	if err != nil {
		t.Fatalf("无虚拟 IP 审批失败: %v", err)
	}
	if len(resNoVIP.Credentials) != 0 {
		t.Fatalf("无虚拟 IP 不应签发数据面证书: %d", len(resNoVIP.Credentials))
	}
	if resNoVIP.Mgmt == nil {
		t.Fatal("无虚拟 IP 仍应签发管理证书")
	}
	var noVIPRow entity.SDWANNode
	if err := db.Where("id = ?", noVIP.ID).Take(&noVIPRow).Error; err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if !strings.Contains(noVIPRow.RemarkInfo, "未分配虚拟 IP") {
		t.Fatalf("备注未说明跳过原因: %q", noVIPRow.RemarkInfo)
	}
}

// TestSDWANApproveAutoAllocatesSubnetAndVIP 覆盖审批链路的数据面地址补齐：
// 网络没有子网时自动创建默认虚拟子网，并从 IPAM 分配虚拟 IP 回写绑定，
// 使 Nebula 证书始终携带可路由地址；同一网络内多节点复用子网、地址互不冲突。
func TestSDWANApproveAutoAllocatesSubnetAndVIP(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	net := mustCreateSDWANNetwork(t, svc, p1, simpleSDWANNetworkReq("auto-net", "auto-net", "10.60.0.0/24"))

	approve := func(sn string) (*SDWANApproveNodeResult, *entity.SDWANNode) {
		t.Helper()
		node := mustCreateSDWANNode(t, svc, p1, sn)
		mustSeedSDWANEnrollment(t, db, p1.TenantID, node.ID, sn)
		mustBindSDWANNode(t, db, p1.TenantID, node.ID, net.ID, "", "joining")
		res, err := svc.ApproveSDWANNode(ctx, node.ID, &SDWANApproveNodeReq{
			NetworkIDs:   []uint64{net.ID},
			LifetimeDays: 30,
		}, p1)
		if err != nil {
			t.Fatalf("审批节点失败(sn=%s): %v", sn, err)
		}
		return res, node
	}

	res1, node1 := approve("SN-AUTO-1")
	if len(res1.Credentials) != 1 {
		t.Fatalf("应签发 1 张数据面证书，实际 %d", len(res1.Credentials))
	}
	cred1 := res1.Credentials[0]
	if cred1.VirtualIP == "" {
		t.Fatal("审批返回的数据面证书缺少虚拟 IP")
	}
	if !strings.HasPrefix(cred1.VirtualIP, "10.60.0.") {
		t.Fatalf("虚拟 IP 不在网络网段内: %s", cred1.VirtualIP)
	}
	if cred1.VirtualIP == "10.60.0.1" {
		t.Fatalf("虚拟 IP 不应占用网关: %s", cred1.VirtualIP)
	}

	// 自动子网：恰好 1 个、启用且已发布，节点绑定回写 subnet_id/virtual_ip。
	var subnets []entity.SDWANSubnet
	if err := db.Where("tenant_id = ? AND network_id = ?", p1.TenantID, net.ID).Find(&subnets).Error; err != nil {
		t.Fatalf("查询子网失败: %v", err)
	}
	if len(subnets) != 1 {
		t.Fatalf("应自动创建 1 个子网，实际 %d", len(subnets))
	}
	sub := subnets[0]
	if sub.Status != 1 || !sub.Published {
		t.Fatalf("自动子网应为启用且已发布: %+v", sub)
	}
	if sub.CIDR != "10.60.0.0/24" {
		t.Fatalf("自动子网网段异常: %s", sub.CIDR)
	}
	var binding entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", p1.TenantID, node1.ID, net.ID).Take(&binding).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}
	if binding.SubnetID != sub.ID || binding.VirtualIP != cred1.VirtualIP {
		t.Fatalf("绑定未回写虚拟地址: %+v", binding)
	}
	var alloc entity.SDWANIPAllocation
	if err := db.Where("tenant_id = ? AND network_id = ? AND node_id = ? AND status = ?",
		p1.TenantID, net.ID, node1.ID, "allocated").Take(&alloc).Error; err != nil {
		t.Fatalf("IPAM 记录缺失: %v", err)
	}
	if alloc.IP != cred1.VirtualIP || alloc.SubnetID != sub.ID {
		t.Fatalf("IPAM 记录与证书不一致: %+v", alloc)
	}

	// 第二个节点复用同一子网，地址互不冲突。
	res2, node2 := approve("SN-AUTO-2")
	if len(res2.Credentials) != 1 {
		t.Fatalf("第二个节点应签发 1 张数据面证书，实际 %d", len(res2.Credentials))
	}
	cred2 := res2.Credentials[0]
	if cred2.VirtualIP == "" || cred2.VirtualIP == cred1.VirtualIP {
		t.Fatalf("第二个节点虚拟 IP 异常: %q (第一个 %q)", cred2.VirtualIP, cred1.VirtualIP)
	}
	if n := sdwanCount(t, db, &entity.SDWANSubnet{}, "tenant_id = ? AND network_id = ?", p1.TenantID, net.ID); n != 1 {
		t.Fatalf("复用既有子网时不应重复创建，实际 %d", n)
	}
	var binding2 entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", p1.TenantID, node2.ID, net.ID).Take(&binding2).Error; err != nil {
		t.Fatalf("查询第二个节点绑定失败: %v", err)
	}
	if binding2.VirtualIP != cred2.VirtualIP || binding2.SubnetID != sub.ID {
		t.Fatalf("第二个节点绑定回写异常: %+v", binding2)
	}
}

// ---------------------------------------------------------------------------
// 阻断与资产清理
// ---------------------------------------------------------------------------

func TestSDWANEnrollBlockRevokesAssets(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	net, sub, node, _, _ := mustCreateApprovedSDWANNode(t, svc, db, p1, "SN-BLOCK", "10.40.0.0/24")

	// 为节点分配一个虚拟地址，阻断后应被释放。
	_, err := ipam.New(db).Allocate(ctx, p1.TenantID, net.ID, sub.ID, node.ID)
	if err != nil {
		t.Fatalf("分配虚拟 IP 失败: %v", err)
	}

	if err := svc.BlockSDWANNode(ctx, node.ID, "安全策略", p1); err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	fresh, err := svc.GetSDWANNode(ctx, node.ID, p1)
	if err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if fresh.Status != "blocked" || fresh.RemarkInfo != "安全策略" {
		t.Fatalf("节点未进入阻断态: %+v", fresh)
	}
	if n := sdwanCount(t, db, &entity.SDWANCert{}, "tenant_id = ? AND node_id = ? AND status = ?", p1.TenantID, node.ID, "issued"); n != 0 {
		t.Fatalf("阻断后仍存在有效证书: %d", n)
	}
	if n := sdwanCount(t, db, &entity.SDWANCert{}, "tenant_id = ? AND node_id = ? AND status = ?", p1.TenantID, node.ID, "revoked"); n != 2 {
		t.Fatalf("应吊销两张证书: %d", n)
	}
	if n := sdwanCount(t, db, &entity.SDWANIPAllocation{}, "tenant_id = ? AND node_id = ? AND status = ?", p1.TenantID, node.ID, "allocated"); n != 0 {
		t.Fatalf("阻断后仍存在已分配地址: %d", n)
	}
	var binding entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ?", p1.TenantID, node.ID).Take(&binding).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}
	if binding.Status != "error" {
		t.Fatalf("绑定状态应为 error，实际 %s", binding.Status)
	}

	// 阻断幂等。
	if err := svc.BlockSDWANNode(ctx, node.ID, "再次阻断", p1); err != nil {
		t.Fatalf("重复阻断失败: %v", err)
	}

	// 阻断节点不能重新入网。
	token := mustIssueSDWANEnrollToken(t, svc, p1, nil, 1)
	_, err = svc.SubmitSDWANEnrollment(ctx, &SDWANEnrollmentSubmitReq{Token: token.PlainToken, SN: "SN-BLOCK"}, "1.1.1.1")
	requireSDWANCode(t, err, 70103)

	// 吊销（软删除）复用同一清理逻辑。
	if err := svc.RevokeSDWANNode(ctx, node.ID, p1); err != nil {
		t.Fatalf("吊销节点失败: %v", err)
	}
	if n := sdwanCount(t, db.Unscoped(), &entity.SDWANNode{}, "id = ? AND status = ?", node.ID, "revoked"); n != 1 {
		t.Fatalf("吊销后节点应标记 revoked: %d", n)
	}
	if _, err := svc.GetSDWANNode(ctx, node.ID, p1); err == nil {
		t.Fatal("吊销后仍能获取节点")
	}
}

// ---------------------------------------------------------------------------
// 证书续期
// ---------------------------------------------------------------------------

func TestSDWANEnrollRenewRotatesSerial(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	net, _, node, _, cred := mustCreateApprovedSDWANNode(t, svc, db, p1, "SN-RENEW", "10.50.0.0/24")
	oldSerial := cred.Serial

	renewed, err := svc.RenewSDWANNodeCert(ctx, node.ID, net.ID, 30*24*time.Hour, p1)
	if err != nil {
		t.Fatalf("证书续期失败: %v", err)
	}
	if renewed.Serial == oldSerial {
		t.Fatalf("续期应产生新序列号: %s", renewed.Serial)
	}
	var old entity.SDWANCert
	if err := db.Where("tenant_id = ? AND serial = ?", p1.TenantID, oldSerial).Take(&old).Error; err != nil {
		t.Fatalf("查询旧证书失败: %v", err)
	}
	if old.Status != "renewed" {
		t.Fatalf("旧证书应标记 renewed，实际 %s", old.Status)
	}
	fresh, err := svc.GetSDWANNode(ctx, node.ID, p1)
	if err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if fresh.CertSerial != renewed.Serial {
		t.Fatalf("节点证书序列号未更新: %s", fresh.CertSerial)
	}
	var binding entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", p1.TenantID, node.ID, net.ID).Take(&binding).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}
	if binding.ConfigVersion != 2 {
		t.Fatalf("续期应使配置版本变为 2，实际 %d", binding.ConfigVersion)
	}

	// 跨租户续期视为节点不存在。
	_, err = svc.RenewSDWANNodeCert(ctx, node.ID, net.ID, 0, p2)
	requireSDWANCode(t, err, 70101)

	// 未曾签发的网络没有可续期证书。
	_, err = svc.RenewSDWANNodeCert(ctx, node.ID, 999999, 0, p1)
	requireSDWANCode(t, err, 70203)

	// 阻断后不允许续期。
	if err := svc.BlockSDWANNode(ctx, node.ID, "阻断", p1); err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	_, err = svc.RenewSDWANNodeCert(ctx, node.ID, net.ID, 0, p1)
	requireSDWANCode(t, err, 70103)
}
