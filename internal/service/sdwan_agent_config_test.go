package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
)

// 本文件覆盖 WS2-2b Agent 侧配置拉取/回执与凭据刷新：
// 节点维度隔离、未变化仍返回 payload、回执归属校验与版本保护、凭据只读刷新、
// 以及心跳 health 可选语义。

// sdwanAgentPullRootDir 生成节点侧合法实例目录（跨平台绝对路径）。
func sdwanAgentPullRootDir(networkID uint64) string {
	return filepath.Join(os.TempDir(), "sdwan-agent-test", strconv.FormatUint(networkID, 10))
}

// TestSDWANAgentPullConfigScopedToNode 验证拉取严格按令牌主体节点隔离。
func TestSDWANAgentPullConfigScopedToNode(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "acfgscope", "10.70.0.0/24", "deny")
	// 灯塔节点补齐数据面证书，使其也能独立编译拉取，用于对比 DeliveryID。
	mustSeedSDWANConfigCert(t, f.db, f.p.TenantID, f.lhNode.ID, f.network.ID, "SERIAL-ACFG-LH")

	ctx := context.Background()
	memberInfo := &principal.AgentInfo{TenantID: f.p.TenantID, NodeID: f.node.ID}

	memberResult, err := f.svc.PullSDWANAgentConfig(ctx, &SDWANAgentConfigReq{
		NetworkID: f.network.ID,
		RootDir:   sdwanAgentPullRootDir(f.network.ID),
	}, memberInfo)
	if err != nil {
		t.Fatalf("成员节点拉取配置失败: %v", err)
	}
	if memberResult.NodeID != f.node.ID || memberResult.NetworkID != f.network.ID {
		t.Fatalf("拉取结果节点/网络标识不匹配: %+v", memberResult)
	}
	if memberResult.DeliveryID == 0 || memberResult.Payload == "" {
		t.Fatalf("拉取结果缺少下发记录或配置内容: %+v", memberResult)
	}
	if memberResult.Unchanged {
		t.Fatalf("首次拉取不应标记为 unchanged")
	}
	if memberResult.Status != "delivered" {
		t.Fatalf("拉取后状态期望 delivered，实际 %s", memberResult.Status)
	}

	var memberDelivery entity.SDWANConfigDelivery
	if err := f.db.Where("id = ?", memberResult.DeliveryID).Take(&memberDelivery).Error; err != nil {
		t.Fatalf("读取成员节点下发记录失败: %v", err)
	}
	if memberDelivery.NodeID != f.node.ID {
		t.Fatalf("下发记录节点归属错误: %d", memberDelivery.NodeID)
	}
	if memberDelivery.Status != "delivered" || memberDelivery.DeliveredAt == nil {
		t.Fatalf("成员节点下发记录未标记送达: status=%s deliveredAt=%v", memberDelivery.Status, memberDelivery.DeliveredAt)
	}

	lhInfo := &principal.AgentInfo{TenantID: f.p.TenantID, NodeID: f.lhNode.ID}
	lhResult, err := f.svc.PullSDWANAgentConfig(ctx, &SDWANAgentConfigReq{
		NetworkID: f.network.ID,
		RootDir:   sdwanAgentPullRootDir(f.network.ID),
	}, lhInfo)
	if err != nil {
		t.Fatalf("灯塔节点拉取配置失败: %v", err)
	}
	if lhResult.NodeID != f.lhNode.ID {
		t.Fatalf("灯塔拉取返回了其他节点: %d", lhResult.NodeID)
	}
	if lhResult.DeliveryID == memberResult.DeliveryID {
		t.Fatalf("不同节点不应复用同一条下发记录")
	}

	// 未绑定网络的节点：拉取应失败，且不得产生任何下发记录。
	orphan := mustCreateSDWANNode(t, f.svc, f.p, "SN-ACFG-ORPHAN")
	_, err = f.svc.PullSDWANAgentConfig(ctx, &SDWANAgentConfigReq{
		NetworkID: f.network.ID,
		RootDir:   sdwanAgentPullRootDir(f.network.ID),
	}, &principal.AgentInfo{TenantID: f.p.TenantID, NodeID: orphan.ID})
	requireSDWANCode(t, err, 70109)
	if n := sdwanCount(t, f.db, &entity.SDWANConfigDelivery{},
		"node_id = ?", orphan.ID); n != 0 {
		t.Fatalf("未绑定节点不应产生下发记录，实际 %d", n)
	}
}

// TestSDWANAgentPullConfigUnchangedStillReturnsPayload 验证去重时仍返回完整 payload。
func TestSDWANAgentPullConfigUnchangedStillReturnsPayload(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "acfgrepeat", "10.71.0.0/24", "deny")
	ctx := context.Background()
	info := &principal.AgentInfo{TenantID: f.p.TenantID, NodeID: f.node.ID}
	req := &SDWANAgentConfigReq{
		NetworkID: f.network.ID,
		RootDir:   sdwanAgentPullRootDir(f.network.ID),
	}

	first, err := f.svc.PullSDWANAgentConfig(ctx, req, info)
	if err != nil {
		t.Fatalf("首次拉取失败: %v", err)
	}
	second, err := f.svc.PullSDWANAgentConfig(ctx, req, info)
	if err != nil {
		t.Fatalf("二次拉取失败: %v", err)
	}
	if !second.Unchanged {
		t.Fatalf("相同输入二次拉取应标记为 unchanged")
	}
	if second.Payload == "" {
		t.Fatalf("unchanged 时仍必须返回完整 payload")
	}
	if second.DeliveryID != first.DeliveryID || second.Version != first.Version {
		t.Fatalf("unchanged 应复用同一下发记录: first=%+v second=%+v", first, second)
	}
	if second.Fingerprint != first.Fingerprint {
		t.Fatalf("unchanged 指纹应保持一致")
	}
}

// TestSDWANAgentAckScopedToNode 验证回执不能跨节点，且成功后幂等。
func TestSDWANAgentAckScopedToNode(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "acfgack", "10.72.0.0/24", "deny")
	ctx := context.Background()
	info := &principal.AgentInfo{TenantID: f.p.TenantID, NodeID: f.node.ID}

	pulled, err := f.svc.PullSDWANAgentConfig(ctx, &SDWANAgentConfigReq{
		NetworkID: f.network.ID,
		RootDir:   sdwanAgentPullRootDir(f.network.ID),
	}, info)
	if err != nil {
		t.Fatalf("拉取配置失败: %v", err)
	}

	// 同租户另一个节点回执本节点记录：必须按不存在处理。
	otherInfo := &principal.AgentInfo{TenantID: f.p.TenantID, NodeID: f.lhNode.ID}
	err = f.svc.AckSDWANAgentConfig(ctx, &SDWANConfigAckReq{
		DeliveryID: pulled.DeliveryID,
		Version:    pulled.Version,
		Success:    true,
	}, otherInfo)
	requireSDWANCode(t, err, 70605)

	if err := f.svc.AckSDWANAgentConfig(ctx, &SDWANConfigAckReq{
		DeliveryID: pulled.DeliveryID,
		Version:    pulled.Version,
		Success:    true,
	}, info); err != nil {
		t.Fatalf("本节点回执失败: %v", err)
	}

	var delivery entity.SDWANConfigDelivery
	if err := f.db.Where("id = ?", pulled.DeliveryID).Take(&delivery).Error; err != nil {
		t.Fatalf("读取下发记录失败: %v", err)
	}
	if delivery.Status != "acked" || delivery.AckedAt == nil {
		t.Fatalf("回执后状态异常: status=%s ackedAt=%v", delivery.Status, delivery.AckedAt)
	}

	// 重复回执同一版本应幂等。
	if err := f.svc.AckSDWANAgentConfig(ctx, &SDWANConfigAckReq{
		DeliveryID: pulled.DeliveryID,
		Version:    pulled.Version,
		Success:    true,
	}, info); err != nil {
		t.Fatalf("重复回执应幂等，实际: %v", err)
	}
}

// TestSDWANAgentAckVersionMismatch 验证版本不一致时拒绝回执。
func TestSDWANAgentAckVersionMismatch(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "acfgver", "10.73.0.0/24", "deny")
	ctx := context.Background()
	info := &principal.AgentInfo{TenantID: f.p.TenantID, NodeID: f.node.ID}

	pulled, err := f.svc.PullSDWANAgentConfig(ctx, &SDWANAgentConfigReq{
		NetworkID: f.network.ID,
		RootDir:   sdwanAgentPullRootDir(f.network.ID),
	}, info)
	if err != nil {
		t.Fatalf("拉取配置失败: %v", err)
	}

	err = f.svc.AckSDWANAgentConfig(ctx, &SDWANConfigAckReq{
		DeliveryID: pulled.DeliveryID,
		Version:    pulled.Version + 1,
		Success:    true,
	}, info)
	requireSDWANCode(t, err, 70601)
}

// TestSDWANAgentRefreshCredentials 验证只读刷新已签发证书，并阻止阻断/跨租户访问。
func TestSDWANAgentRefreshCredentials(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	_, node, _ := mustApproveNodeWithBinding(t, svc, db, p1, "SN-ACFG-CRED", "10.74.0.0/24")
	info := &principal.AgentInfo{TenantID: p1.TenantID, NodeID: node.ID}

	result, err := svc.RefreshSDWANAgentCredentials(ctx, info)
	if err != nil {
		t.Fatalf("刷新凭据失败: %v", err)
	}
	if result.NodeID != node.ID || result.SN != node.SN {
		t.Fatalf("刷新结果节点标识异常: %+v", result)
	}
	// 证书刷新同样要回传租户 ID，节点侧据此校验目录/配置归属。
	if result.TenantID != p1.TenantID {
		t.Fatalf("刷新结果 tenantId 异常: got=%d want=%d", result.TenantID, p1.TenantID)
	}
	rawCred, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("序列化刷新结果失败: %v", err)
	}
	if !strings.Contains(string(rawCred), `"tenantId":"`+strconv.FormatUint(p1.TenantID, 10)+`"`) {
		t.Fatalf("tenantId 未按字符串编码: %s", rawCred)
	}
	if result.ServerTime.IsZero() {
		t.Fatalf("刷新结果缺少服务器时间")
	}

	foundDataPlane := false
	for _, cred := range result.Credentials {
		if cred.Kind != pki.KindNebula {
			continue
		}
		foundDataPlane = true
		if cred.CertPEM == "" || cred.KeyPEM == "" || cred.CAPEM == "" {
			t.Fatalf("数据面凭据材料不完整: %+v", cred)
		}
	}
	if !foundDataPlane {
		t.Fatalf("刷新结果缺少数据面证书: %+v", result.Credentials)
	}

	// 跨租户：同一节点 ID 但不同租户必须按不存在处理。
	_, err = svc.RefreshSDWANAgentCredentials(ctx, &principal.AgentInfo{TenantID: p2.TenantID, NodeID: node.ID})
	requireSDWANCode(t, err, 70101)

	// 阻断后拒绝刷新。
	if err := svc.BlockSDWANNode(ctx, node.ID, "隔离", p1); err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	_, err = svc.RefreshSDWANAgentCredentials(ctx, info)
	requireSDWANCode(t, err, 70103)
}

// TestSDWANAgentHeartbeatHealthOptional 验证未上报 health 时不覆盖库中已有值。
func TestSDWANAgentHeartbeatHealthOptional(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)

	_, node, _ := mustApproveNodeWithBinding(t, svc, db, p1, "SN-ACFG-HB", "10.75.0.0/24")
	info := &principal.AgentInfo{TenantID: p1.TenantID, NodeID: node.ID}

	health := 42
	if _, err := svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{Health: &health}, info); err != nil {
		t.Fatalf("上报 health 心跳失败: %v", err)
	}

	var afterFirst entity.SDWANNode
	if err := db.Where("id = ?", node.ID).Take(&afterFirst).Error; err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	if afterFirst.Health != 42 {
		t.Fatalf("首次心跳后 health 期望 42，实际 %d", afterFirst.Health)
	}

	// 不携带 health 的心跳不得把库中值重置。
	if _, err := svc.HeartbeatForAgent(ctx, &SDWANAgentHeartbeatReq{}, info); err != nil {
		t.Fatalf("可选 health 心跳失败: %v", err)
	}
	var afterSecond entity.SDWANNode
	if err := db.Where("id = ?", node.ID).Take(&afterSecond).Error; err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	if afterSecond.Health != 42 {
		t.Fatalf("未上报 health 时不应覆盖已有值，期望 42，实际 %d", afterSecond.Health)
	}
}
