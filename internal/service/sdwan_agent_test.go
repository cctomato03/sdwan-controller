package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件覆盖 WS2-2a：一次性领取、长期 Agent 令牌、NodeAuth 依赖的令牌校验、
// 心跳与重新领取。重点验证安全边界（一次性、无复活、租户隔离、统一错误）。
//
// ---------------------------------------------------------------------------
// 测试夹具
// ---------------------------------------------------------------------------

// mustApproveNodeWithBinding 走完“签发入网令牌 -> Agent 提交 -> 绑定网络 -> 审批”
// 的完整链路，返回处于 ready 的节点与已耗尽的 ZTP 令牌。
func mustApproveNodeWithBinding(t *testing.T, svc *Service, db *gorm.DB, p *principal.Info, sn, cidr string) (*entity.SDWANNetwork, *entity.SDWANNode, *SDWANEnrollmentTokenIssued) {
	t.Helper()
	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("agent-net-"+sn, strings.ToLower("an-"+sn), cidr))
	mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("agent-sub-"+sn, cidr))

	token := mustIssueSDWANEnrollToken(t, svc, p, []uint64{net.ID}, 1)
	submitted := mustSubmitSDWANEnroll(t, svc, token.PlainToken, sn)
	vip := firstHostIP(cidr)
	mustBindSDWANNode(t, db, p.TenantID, submitted.Node.ID, net.ID, vip, "joining")
	now := time.Now()
	if err := db.Create(&entity.SDWANIPAllocation{
		Base:        entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:    p.TenantID,
		NetworkID:   net.ID,
		NodeID:      submitted.Node.ID,
		IP:          vip,
		Status:      "allocated",
		AllocatedAt: now,
	}).Error; err != nil {
		t.Fatalf("写入测试 IP 分配失败: %v", err)
	}

	if _, err := svc.ApproveSDWANNode(context.Background(), submitted.Node.ID, &SDWANApproveNodeReq{
		NetworkIDs:   []uint64{net.ID},
		LifetimeDays: 30,
	}, p); err != nil {
		t.Fatalf("审批节点失败: %v", err)
	}
	node, err := svc.GetSDWANNode(context.Background(), submitted.Node.ID, p)
	if err != nil {
		t.Fatalf("重新读取节点失败: %v", err)
	}
	return net, node, token
}

// mustClaimAgent 领取一次凭据，返回结果（用于构造已领取、已持有 Agent 令牌的状态）。
func mustClaimAgent(t *testing.T, svc *Service, plain, sn string) *SDWANEnrollClaimResult {
	t.Helper()
	res, err := svc.ClaimSDWANEnrollment(context.Background(), &SDWANEnrollClaimReq{Token: plain, SN: sn}, "10.0.0.9")
	if err != nil {
		t.Fatalf("领取入网凭据失败(sn=%s): %v", sn, err)
	}
	return res
}

// seedAgentToken 直接写入一枚 Agent 令牌，便于构造过期/吊销/跨租户等场景。
func seedAgentToken(t *testing.T, db *gorm.DB, tenantID, nodeID uint64, plain, status string, expires *time.Time) *entity.SDWANNodeToken {
	t.Helper()
	now := time.Now()
	token := &entity.SDWANNodeToken{
		Base:      entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:  tenantID,
		NodeID:    nodeID,
		Name:      "seed-" + plain,
		TokenHash: HashAgentToken(plain),
		TokenHint: plain,
		Status:    status,
		ExpiresAt: expires,
	}
	if err := db.Create(token).Error; err != nil {
		t.Fatalf("写入测试 Agent 令牌失败: %v", err)
	}
	return token
}

func futureTime(d time.Duration) *time.Time {
	v := time.Now().Add(d)
	return &v
}

// ---------------------------------------------------------------------------
// 公开状态 + 一次性领取
// ---------------------------------------------------------------------------

func TestSDWANEnrollStatusAndClaimOnce(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	_, node, token := mustApproveNodeWithBinding(t, svc, db, p1, "SN-CLAIM-OK", "10.60.0.0/24")

	status, err := svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{Token: token.PlainToken, SN: "SN-CLAIM-OK"})
	if err != nil {
		t.Fatalf("查询入网状态失败: %v", err)
	}
	if status.Stage != "ready" || status.Claimed || !status.Ready || status.NodeStatus != "online" {
		t.Fatalf("审批后状态异常: %+v", status)
	}
	if status.Message != "审批完成，可领取入网凭据" {
		t.Fatalf("状态提示异常: %q", status.Message)
	}

	claimed := mustClaimAgent(t, svc, token.PlainToken, "SN-CLAIM-OK")
	if claimed.NodeID != node.ID || claimed.Stage != "ready" {
		t.Fatalf("领取结果节点/阶段异常: %+v", claimed)
	}
	// 节点侧 Agent 必须能从领取结果得知所属租户；否则无法计算实例目录。
	if claimed.TenantID != p1.TenantID {
		t.Fatalf("领取结果 tenantId 异常: got=%d want=%d", claimed.TenantID, p1.TenantID)
	}
	rawClaim, err := json.Marshal(claimed)
	if err != nil {
		t.Fatalf("序列化领取结果失败: %v", err)
	}
	// uint64 必须编码为字符串，避免前端/节点侧 JS 精度丢失。
	if !strings.Contains(string(rawClaim), `"tenantId":"`+strconv.FormatUint(p1.TenantID, 10)+`"`) {
		t.Fatalf("tenantId 未按字符串编码: %s", rawClaim)
	}
	if len(claimed.AgentToken) != 64 {
		t.Fatalf("Agent 令牌应为 32 字节 hex，实际 %d", len(claimed.AgentToken))
	}
	if claimed.TokenExpires == nil || time.Until(*claimed.TokenExpires) < 364*24*time.Hour {
		t.Fatalf("Agent 令牌默认有效期应约 365 天: %v", claimed.TokenExpires)
	}
	if len(claimed.Credentials) != 1 || claimed.Mgmt == nil {
		t.Fatalf("领取凭据数量异常: data=%d mgmt=%v", len(claimed.Credentials), claimed.Mgmt)
	}
	cred := claimed.Credentials[0]
	if cred.VirtualIP != firstHostIP("10.60.0.0/24") {
		t.Fatalf("数据面虚拟 IP 异常: %s", cred.VirtualIP)
	}
	if cred.KeyPEM == "" || cred.CAPEM == "" || cred.CertPEM == "" {
		t.Fatal("领取的数据面凭据不完整")
	}
	if claimed.Mgmt.KeyPEM == "" || claimed.Mgmt.CAPEM == "" {
		t.Fatal("领取的管理证书不完整")
	}

	var agentRow entity.SDWANNodeToken
	if err := db.Where("tenant_id = ? AND node_id = ?", p1.TenantID, node.ID).Take(&agentRow).Error; err != nil {
		t.Fatalf("查询 Agent 令牌失败: %v", err)
	}
	if agentRow.TokenHash != HashAgentToken(claimed.AgentToken) {
		t.Fatal("Agent 令牌未按 SHA-256 存储")
	}
	if agentRow.TokenHash == claimed.AgentToken {
		t.Fatal("数据库不应保存 Agent 令牌明文")
	}
	if agentRow.Status != "active" || agentRow.TenantID != p1.TenantID || agentRow.NodeID != node.ID {
		t.Fatalf("Agent 令牌字段异常: %+v", agentRow)
	}
	if agentRow.TokenHint != claimed.AgentToken[:4]+"****"+claimed.AgentToken[len(claimed.AgentToken)-4:] {
		t.Fatalf("Agent 令牌提示位异常: %s", agentRow.TokenHint)
	}

	var enrollment entity.SDWANEnrollment
	if err := db.Where("tenant_id = ? AND node_id = ?", p1.TenantID, node.ID).Order("id DESC").Take(&enrollment).Error; err != nil {
		t.Fatalf("查询入网记录失败: %v", err)
	}
	if enrollment.ClaimedAt == nil || enrollment.ClaimedIP != "10.0.0.9" || enrollment.Stage != "ready" {
		t.Fatalf("入网记录未标记领取: %+v", enrollment)
	}
	fresh, err := svc.GetSDWANNode(ctx, node.ID, p1)
	if err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if fresh.Status != "online" || fresh.LastSeen == nil {
		t.Fatalf("领取后节点应上线: %+v", fresh)
	}

	after, err := svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{Token: token.PlainToken, SN: "SN-CLAIM-OK"})
	if err != nil {
		t.Fatalf("领取后查询状态失败: %v", err)
	}
	if !after.Claimed || after.ClaimedAt == nil || after.Message != "入网凭据已领取，如需重新领取请联系管理员" {
		t.Fatalf("领取后状态异常: %+v", after)
	}

	// 同一凭据不可重复领取；也不会再签发第二枚 Agent 令牌。
	_, err = svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: token.PlainToken, SN: "SN-CLAIM-OK"}, "10.0.0.9")
	requireSDWANCode(t, err, 70111)
	if n := sdwanCount(t, db, &entity.SDWANNodeToken{}, "tenant_id = ? AND node_id = ?", p1.TenantID, node.ID); n != 1 {
		t.Fatalf("重复领取不应签发新令牌: %d", n)
	}

	// 令牌与 SN 不匹配统一视为令牌无效，避免枚举。
	_, err = svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: token.PlainToken, SN: "SN-NOT-MINE"}, "10.0.0.9")
	requireSDWANCode(t, err, 70104)
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{Token: token.PlainToken, SN: "SN-NOT-MINE"})
	requireSDWANCode(t, err, 70104)
}

func TestSDWANClaimNotReadyBlockedAndRevoked(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	// 已提交但未审批：不可领取。
	pendingToken := mustIssueSDWANEnrollToken(t, svc, p1, nil, 1)
	mustSubmitSDWANEnroll(t, svc, pendingToken.PlainToken, "SN-CLAIM-PENDING")
	_, err := svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: pendingToken.PlainToken, SN: "SN-CLAIM-PENDING"}, "10.0.0.1")
	requireSDWANCode(t, err, 70112)

	// 审批后被阻断：领取必须失败，且事务回滚不得留下 claimed_at。
	_, blockedNode, blockedToken := mustApproveNodeWithBinding(t, svc, db, p1, "SN-CLAIM-BLOCK", "10.61.0.0/24")
	if err := svc.BlockSDWANNode(ctx, blockedNode.ID, "安全检查", p1); err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	_, err = svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: blockedToken.PlainToken, SN: "SN-CLAIM-BLOCK"}, "10.0.0.1")
	requireSDWANCode(t, err, 70103)
	var blockedEnr entity.SDWANEnrollment
	if err := db.Where("tenant_id = ? AND node_id = ?", p1.TenantID, blockedNode.ID).Order("id DESC").Take(&blockedEnr).Error; err != nil {
		t.Fatalf("查询入网记录失败: %v", err)
	}
	if blockedEnr.ClaimedAt != nil {
		t.Fatal("领取失败后不应留下 claimed_at")
	}

	// 入网令牌被吊销后不得继续领取。
	_, revokedNode, revokedToken := mustApproveNodeWithBinding(t, svc, db, p1, "SN-CLAIM-REVOKE", "10.62.0.0/24")
	if err := db.Model(&entity.SDWANEnrollmentToken{}).
		Where("id = ? AND tenant_id = ?", revokedToken.Token.ID, p1.TenantID).
		Update("status", "revoked").Error; err != nil {
		t.Fatalf("吊销入网令牌失败: %v", err)
	}
	_, err = svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: revokedToken.PlainToken, SN: "SN-CLAIM-REVOKE"}, "10.0.0.1")
	requireSDWANCode(t, err, 70104)
	if _, err := svc.GetSDWANNode(ctx, revokedNode.ID, p1); err != nil {
		t.Fatalf("节点状态不应受失败领取影响: %v", err)
	}
}

func TestSDWANClaimConcurrentOnlyOneSucceeds(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	p1 := sdwanTestPrincipal(1)

	// SQLite 单连接串行化事务，使并发领取的竞争点落在条件 UPDATE 上，
	// 避免测试因数据库锁超时而不稳定。
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("获取底层连接失败: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)

	_, node, token := mustApproveNodeWithBinding(t, svc, db, p1, "SN-CLAIM-RACE", "10.63.0.0/24")

	start := make(chan struct{})
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.ClaimSDWANEnrollment(context.Background(), &SDWANEnrollClaimReq{
				Token: token.PlainToken,
				SN:    "SN-CLAIM-RACE",
			}, "10.0.0.1")
			errCh <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)

	success, claimed := 0, 0
	for err := range errCh {
		if err == nil {
			success++
			continue
		}
		var appErr interface{ Error() string }
		_ = appErr
		requireSDWANCode(t, err, 70111)
		claimed++
	}
	if success != 1 || claimed != 1 {
		t.Fatalf("并发领取应只有一个成功: success=%d claimed=%d", success, claimed)
	}
	if n := sdwanCount(t, db, &entity.SDWANNodeToken{}, "tenant_id = ? AND node_id = ?", p1.TenantID, node.ID); n != 1 {
		t.Fatalf("并发领取只应签发一枚 Agent 令牌: %d", n)
	}
}

// ---------------------------------------------------------------------------
// NodeAuth：Agent 长期令牌校验
// ---------------------------------------------------------------------------

func TestSDWANAgentTokenAuthentication(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	_, node, _ := mustApproveNodeWithBinding(t, svc, db, p1, "SN-AUTH", "10.64.0.0/24")

	plain := "valid-agent-token-0001"
	row := seedAgentToken(t, db, p1.TenantID, node.ID, plain, "active", futureTime(24*time.Hour))

	info, err := svc.AuthenticateAgentToken(ctx, plain)
	if err != nil {
		t.Fatalf("有效令牌校验失败: %v", err)
	}
	if info.TenantID != p1.TenantID || info.NodeID != node.ID || info.TokenID != row.ID {
		t.Fatalf("Agent 主体异常: %+v", info)
	}
	var touched entity.SDWANNodeToken
	if err := db.Where("id = ?", row.ID).Take(&touched).Error; err != nil {
		t.Fatalf("查询令牌失败: %v", err)
	}
	if touched.LastUsedAt == nil {
		t.Fatal("首次校验应刷新 last_used_at")
	}

	// 1 分钟内的重复校验不产生写放大。
	recent := time.Now().Add(-30 * time.Second).Truncate(time.Second)
	if err := db.Model(&entity.SDWANNodeToken{}).Where("id = ?", row.ID).Update("last_used_at", recent).Error; err != nil {
		t.Fatalf("重置 last_used_at 失败: %v", err)
	}
	if _, err := svc.AuthenticateAgentToken(ctx, plain); err != nil {
		t.Fatalf("重复校验失败: %v", err)
	}
	db.Where("id = ?", row.ID).Take(&touched)
	if touched.LastUsedAt == nil || !touched.LastUsedAt.Equal(recent) {
		t.Fatalf("1 分钟内不应刷新 last_used_at: %v", touched.LastUsedAt)
	}

	// 超过 1 分钟则刷新。
	stale := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	if err := db.Model(&entity.SDWANNodeToken{}).Where("id = ?", row.ID).Update("last_used_at", stale).Error; err != nil {
		t.Fatalf("重置 last_used_at 失败: %v", err)
	}
	if _, err := svc.AuthenticateAgentToken(ctx, plain); err != nil {
		t.Fatalf("过期上次使用校验失败: %v", err)
	}
	db.Where("id = ?", row.ID).Take(&touched)
	if touched.LastUsedAt == nil || !touched.LastUsedAt.After(stale) {
		t.Fatalf("超过 1 分钟应刷新 last_used_at: %v", touched.LastUsedAt)
	}

	// 空令牌 / 超长令牌 / 不存在的令牌统一无效。
	if _, err := svc.AuthenticateAgentToken(ctx, "   "); err == nil {
		t.Fatal("空令牌应失败")
	} else {
		requireSDWANCode(t, err, 70110)
	}
	long := make([]byte, 257)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := svc.AuthenticateAgentToken(ctx, string(long)); err == nil {
		t.Fatal("超长令牌应失败")
	} else {
		requireSDWANCode(t, err, 70110)
	}
	_, err = svc.AuthenticateAgentToken(ctx, "no-such-agent-token")
	requireSDWANCode(t, err, 70110)
}

func TestSDWANAgentTokenRejectedStates(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	_, node, _ := mustApproveNodeWithBinding(t, svc, db, p1, "SN-AUTH-STATE", "10.65.0.0/24")
	otherNode := mustCreateSDWANNode(t, svc, p2, "SN-AUTH-OTHER")

	past := time.Now().Add(-time.Hour)
	revokedPlain := "revoked-agent-token"
	expiredPlain := "expired-agent-token"
	ensure := func(label, plain string) {
		if _, err := svc.AuthenticateAgentToken(ctx, plain); err == nil {
			t.Fatalf("%s 令牌不应通过认证", label)
		} else {
			requireSDWANCode(t, err, 70110)
		}
	}
	setNodeStatus := func(status string) {
		if err := db.Model(&entity.SDWANNode{}).Where("id = ?", node.ID).Update("status", status).Error; err != nil {
			t.Fatalf("重置节点状态失败: %v", err)
		}
	}

	setNodeStatus("online")
	seedAgentToken(t, db, p1.TenantID, node.ID, revokedPlain, "revoked", futureTime(time.Hour))
	ensure("吊销", revokedPlain)

	setNodeStatus("online")
	seedAgentToken(t, db, p1.TenantID, node.ID, expiredPlain, "active", &past)
	ensure("过期", expiredPlain)

	setNodeStatus("blocked")
	blockedPlain := "blocked-agent-token"
	seedAgentToken(t, db, p1.TenantID, node.ID, blockedPlain, "active", futureTime(time.Hour))
	if _, err := svc.AuthenticateAgentToken(ctx, blockedPlain); err == nil {
		t.Fatal("阻断节点的令牌不应通过认证")
	} else {
		// 70103 让 Agent 停止 Nebula 实例，而不是当成令牌失效继续转发。
		requireSDWANCode(t, err, 70103)
	}

	setNodeStatus("revoked")
	nodeGonePlain := "revoked-node-agent-token"
	seedAgentToken(t, db, p1.TenantID, node.ID, nodeGonePlain, "active", futureTime(time.Hour))
	if _, err := svc.AuthenticateAgentToken(ctx, nodeGonePlain); err == nil {
		t.Fatal("吊销节点的令牌不应通过认证")
	} else {
		requireSDWANCode(t, err, 70106)
	}

	// 真实吊销会软删除节点；Unscoped 查询仍必须识别出 70106。
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", node.ID).
		Update("deleted", time.Now().UnixMilli()).Error; err != nil {
		t.Fatalf("软删除节点失败: %v", err)
	}
	softDeletedPlain := "soft-deleted-node-agent-token"
	seedAgentToken(t, db, p1.TenantID, node.ID, softDeletedPlain, "active", futureTime(time.Hour))
	if _, err := svc.AuthenticateAgentToken(ctx, softDeletedPlain); err == nil {
		t.Fatal("软删除节点的令牌不应通过认证")
	} else {
		requireSDWANCode(t, err, 70106)
	}
	if err := db.Unscoped().Model(&entity.SDWANNode{}).Where("id = ?", node.ID).
		Update("deleted", 0).Error; err != nil {
		t.Fatalf("恢复节点失败: %v", err)
	}

	// 令牌所属租户与节点租户不一致：视同令牌无效（不能跨租户冒用节点）。
	mismatchPlain := "mismatch-agent-token"
	seedAgentToken(t, db, p2.TenantID, node.ID, mismatchPlain, "active", futureTime(time.Hour))
	if _, err := svc.AuthenticateAgentToken(ctx, mismatchPlain); err == nil {
		t.Fatal("跨租户令牌应失败")
	} else {
		requireSDWANCode(t, err, 70110)
	}
	crossPlain := "cross-node-agent-token"
	seedAgentToken(t, db, p1.TenantID, otherNode.ID, crossPlain, "active", futureTime(time.Hour))
	if _, err := svc.AuthenticateAgentToken(ctx, crossPlain); err == nil {
		t.Fatal("令牌节点不属于令牌租户时应失败")
	} else {
		requireSDWANCode(t, err, 70110)
	}
}

// ---------------------------------------------------------------------------
// 心跳
// ---------------------------------------------------------------------------

func TestSDWANAgentHeartbeat(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	net, node, token := mustApproveNodeWithBinding(t, svc, db, p1, "SN-HB", "10.66.0.0/24")
	claimed := mustClaimAgent(t, svc, token.PlainToken, "SN-HB")
	if _, err := svc.AuthenticateAgentToken(ctx, claimed.AgentToken); err != nil {
		t.Fatalf("领取的 Agent 令牌应可用于认证: %v", err)
	}
	agentInfo := &principal.AgentInfo{TenantID: p1.TenantID, NodeID: node.ID}

	health := 73
	result, err := svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{
		AgentVersion:  "v1.2.3",
		NebulaVersion: "1.9.0",
		Health:        &health,
		PublicIP:      "203.0.113.9",
	}, agentInfo)
	if err != nil {
		t.Fatalf("心跳失败: %v", err)
	}
	if result.NodeID != node.ID || result.NodeStatus != "online" || result.ServerTime.IsZero() {
		t.Fatalf("心跳结果异常: %+v", result)
	}
	if len(result.Networks) != 1 {
		t.Fatalf("心跳网络数应为 1，实际 %d", len(result.Networks))
	}
	nw := result.Networks[0]
	if nw.NetworkID != net.ID || nw.ConfigVersion != 1 || nw.VirtualIP != firstHostIP("10.66.0.0/24") || nw.Role != "member" {
		t.Fatalf("心跳网络字段异常: %+v", nw)
	}

	var fresh entity.SDWANNode
	if err := db.Where("id = ?", node.ID).Take(&fresh).Error; err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if fresh.LastSeen == nil || fresh.Health != 73 || fresh.AgentVersion != "v1.2.3" || fresh.NebulaVer != "1.9.0" || fresh.PublicIP != "203.0.113.9" {
		t.Fatalf("心跳未更新节点字段: %+v", fresh)
	}

	// offline 节点可被心跳恢复为 online。
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", node.ID).Update("status", "offline").Error; err != nil {
		t.Fatalf("置节点离线失败: %v", err)
	}
	result, err = svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{}, agentInfo)
	if err != nil {
		t.Fatalf("离线节点心跳失败: %v", err)
	}
	if result.NodeStatus != "online" {
		t.Fatalf("心跳应恢复 online，实际 %s", result.NodeStatus)
	}

	// 阻断后心跳必须失败，且不能复活节点。
	if err := svc.BlockSDWANNode(ctx, node.ID, "隔离", p1); err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	var before entity.SDWANNode
	db.Where("id = ?", node.ID).Take(&before)
	_, err = svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{AgentVersion: "v9"}, agentInfo)
	requireSDWANCode(t, err, 70103)
	var after entity.SDWANNode
	db.Where("id = ?", node.ID).Take(&after)
	if after.Status != "blocked" || after.AgentVersion == "v9" {
		t.Fatalf("心跳复活了阻断节点: status=%s agent=%s", after.Status, after.AgentVersion)
	}
	if before.LastSeen != nil && after.LastSeen != nil && !after.LastSeen.Equal(*before.LastSeen) {
		t.Fatal("阻断节点的心跳不应刷新 last_seen")
	}

	// 跨租户/不存在节点：节点不存在。
	if _, err := svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{}, &principal.AgentInfo{TenantID: 99, NodeID: node.ID}); err == nil {
		t.Fatal("跨租户心跳应失败")
	} else {
		requireSDWANCode(t, err, 70101)
	}

	// 非法公网 IP / 过长版本被拒绝。
	if _, err := svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{PublicIP: "not-an-ip"}, agentInfo); err == nil {
		t.Fatal("非法公网 IP 应失败")
	} else {
		requireSDWANMessage(t, err, "公网 IP")
	}
	if _, err := svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{AgentVersion: string(make([]byte, 33))}, agentInfo); err == nil {
		t.Fatal("超长 Agent 版本应失败")
	}

	// 未认证主体直接拒绝。
	if _, err := svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{}, nil); err == nil {
		t.Fatal("缺少 Agent 主体应失败")
	} else {
		requireSDWANCode(t, err, 70110)
	}
}

// ---------------------------------------------------------------------------
// 管理员：轮换令牌 / 重新发放领取机会
// ---------------------------------------------------------------------------

func TestSDWANRotateAgentToken(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	_, node, ztp := mustApproveNodeWithBinding(t, svc, db, p1, "SN-ROTATE", "10.67.0.0/24")
	first := mustClaimAgent(t, svc, ztp.PlainToken, "SN-ROTATE")

	issued, err := svc.RotateSDWANNodeAgentToken(ctx, node.ID, &SDWANAgentTokenReq{}, p1)
	if err != nil {
		t.Fatalf("轮换 Agent 令牌失败: %v", err)
	}
	if len(issued.PlainToken) != 64 || issued.Token.ID == 0 || issued.Token.Status != "active" {
		t.Fatalf("轮换结果异常: %+v", issued)
	}
	if issued.Token.TokenHash != HashAgentToken(issued.PlainToken) || issued.Token.TokenHash == issued.PlainToken {
		t.Fatal("轮换令牌未按哈希存储")
	}
	if issued.Token.TenantID != p1.TenantID || issued.Token.NodeID != node.ID {
		t.Fatalf("轮换令牌归属异常: %+v", issued.Token)
	}

	// 旧令牌立即失效，新令牌可用。
	if _, err := svc.AuthenticateAgentToken(ctx, first.AgentToken); err == nil {
		t.Fatal("轮换后旧 Agent 令牌仍有效")
	} else {
		requireSDWANCode(t, err, 70110)
	}
	info, err := svc.AuthenticateAgentToken(ctx, issued.PlainToken)
	if err != nil {
		t.Fatalf("新 Agent 令牌不可用: %v", err)
	}
	if info.NodeID != node.ID {
		t.Fatalf("新令牌主体异常: %+v", info)
	}

	// 阻断后不可轮换。
	if err := svc.BlockSDWANNode(ctx, node.ID, "隔离", p1); err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	_, err = svc.RotateSDWANNodeAgentToken(ctx, node.ID, &SDWANAgentTokenReq{}, p1)
	requireSDWANCode(t, err, 70103)
	// 跨租户视为节点不存在。
	_, err = svc.RotateSDWANNodeAgentToken(ctx, node.ID, &SDWANAgentTokenReq{}, sdwanTestPrincipal(2))
	requireSDWANCode(t, err, 70101)
	// 负数有效期拒绝。
	_, err = svc.RotateSDWANNodeAgentToken(ctx, node.ID, &SDWANAgentTokenReq{ExpiresInDays: -1}, p1)
	requireSDWANMessage(t, err, "不能为负数")
}

func TestSDWANRearmNodeClaim(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	net, node, ztp := mustApproveNodeWithBinding(t, svc, db, p1, "SN-REARM", "10.68.0.0/24")
	first := mustClaimAgent(t, svc, ztp.PlainToken, "SN-REARM")

	result, err := svc.RearmSDWANNodeClaim(ctx, node.ID, &SDWANClaimRearmReq{}, p1)
	if err != nil {
		t.Fatalf("重新发放领取机会失败: %v", err)
	}
	if result.EnrollmentToken == nil || len(result.EnrollmentToken.PlainToken) != 64 {
		t.Fatalf("重新领取应自动签发新的 ZTP 令牌: %+v", result.EnrollmentToken)
	}
	newZTP := result.EnrollmentToken
	if newZTP.Token.TokenHash != HashAgentToken(newZTP.PlainToken) || newZTP.Token.TokenHash == newZTP.PlainToken {
		t.Fatal("新 ZTP 令牌未按哈希存储")
	}
	if newZTP.Token.Status != "active" || newZTP.Token.NodeHint != node.SN || newZTP.Token.MaxUses != 1 || newZTP.Token.Role != "member" {
		t.Fatalf("新 ZTP 令牌字段异常: %+v", newZTP.Token)
	}
	if newZTP.Token.ExpiresAt == nil || !newZTP.Token.ExpiresAt.After(time.Now()) {
		t.Fatal("新 ZTP 令牌有效期异常")
	}
	if newZTP.Token.NetworkIDs == "" {
		t.Fatal("新 ZTP 令牌应绑定节点所在的网络")
	}
	if result.Enrollment == nil || result.Enrollment.ClaimedAt != nil || result.Enrollment.ID == 0 {
		t.Fatalf("入网记录未重置领取状态: %+v", result.Enrollment)
	}
	if result.Node == nil || result.Node.ID != node.ID {
		t.Fatalf("返回节点异常: %+v", result.Node)
	}

	// 旧 Agent 令牌全部吊销。
	if _, err := svc.AuthenticateAgentToken(ctx, first.AgentToken); err == nil {
		t.Fatal("重新领取后旧 Agent 令牌仍有效")
	} else {
		requireSDWANCode(t, err, 70110)
	}
	if n := sdwanCount(t, db, &entity.SDWANNodeToken{}, "tenant_id = ? AND node_id = ? AND status = ?", p1.TenantID, node.ID, "active"); n != 0 {
		t.Fatalf("重新领取后仍有有效 Agent 令牌: %d", n)
	}

	// 旧 ZTP 令牌不再关联入网记录：状态与领取都视为无效。
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{Token: ztp.PlainToken, SN: "SN-REARM"})
	requireSDWANCode(t, err, 70104)
	_, err = svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: ztp.PlainToken, SN: "SN-REARM"}, "10.0.0.1")
	requireSDWANCode(t, err, 70104)

	// 新 ZTP 令牌可以再次领取，并签发新 Agent 令牌。
	second := mustClaimAgent(t, svc, newZTP.PlainToken, "SN-REARM")
	if len(second.AgentToken) != 64 {
		t.Fatal("重新领取未签发新 Agent 令牌")
	}
	if n := sdwanCount(t, db, &entity.SDWANNodeToken{}, "tenant_id = ? AND node_id = ? AND status = ?", p1.TenantID, node.ID, "active"); n != 1 {
		t.Fatalf("重新领取后有效 Agent 令牌应为 1，实际 %d", n)
	}

	// 指定已有有效令牌：不返回明文，仅重指向。
	reuse := mustIssueSDWANEnrollToken(t, svc, p1, []uint64{net.ID}, 2)
	again, err := svc.RearmSDWANNodeClaim(ctx, node.ID, &SDWANClaimRearmReq{TokenID: reuse.Token.ID}, p1)
	if err != nil {
		t.Fatalf("指定令牌重新领取失败: %v", err)
	}
	if again.EnrollmentToken != nil {
		t.Fatal("指定已有令牌不应再次返回明文")
	}
	if again.Enrollment == nil || again.Enrollment.TokenID != reuse.Token.ID || again.Enrollment.ClaimedAt != nil {
		t.Fatalf("入网记录未指向指定令牌: %+v", again.Enrollment)
	}

	// 跨租户令牌视为无效；不存在的令牌同样。
	otherToken := mustIssueSDWANEnrollToken(t, svc, p2, nil, 1)
	_, err = svc.RearmSDWANNodeClaim(ctx, node.ID, &SDWANClaimRearmReq{TokenID: otherToken.Token.ID}, p1)
	requireSDWANCode(t, err, 70104)
	_, err = svc.RearmSDWANNodeClaim(ctx, node.ID, &SDWANClaimRearmReq{TokenID: 999999}, p1)
	requireSDWANCode(t, err, 70104)

	// 未到 ready 的节点不能重新领取。
	pendingNode := mustCreateSDWANNode(t, svc, p1, "SN-REARM-PENDING")
	_, err = svc.RearmSDWANNodeClaim(ctx, pendingNode.ID, &SDWANClaimRearmReq{}, p1)
	requireSDWANCode(t, err, 70112)

	// 跨租户节点不存在。
	_, err = svc.RearmSDWANNodeClaim(ctx, node.ID, &SDWANClaimRearmReq{}, p2)
	requireSDWANCode(t, err, 70101)
}

// 配置对象在测试中可能被重新赋值，校验默认 TTL 读取路径。
func TestSDWANRearmTokenTTLBound(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	_, node, _ := mustApproveNodeWithBinding(t, svc, db, p1, "SN-REARM-TTL", "10.69.0.0/24")
	// 审批链路使用默认配置完成后再放大 TTL，验证 rearm 内部会按上限收敛。
	svc.Cfg = &config.Config{SDWAN: config.SDWAN{PKISecret: "test-pki-secret", EnrollmentTTL: 100 * 365 * 24 * time.Hour}}
	result, err := svc.RearmSDWANNodeClaim(ctx, node.ID, &SDWANClaimRearmReq{}, p1)
	if err != nil {
		t.Fatalf("重新领取失败: %v", err)
	}
	if result.EnrollmentToken == nil || result.EnrollmentToken.Token.ExpiresAt == nil {
		t.Fatal("未签发 ZTP 令牌")
	}
	if d := time.Until(*result.EnrollmentToken.Token.ExpiresAt); d > sdwanMaxEnrollmentTTL+time.Minute {
		t.Fatalf("ZTP 有效期不应超过上限 %v: %v", sdwanMaxEnrollmentTTL, d)
	}
}
