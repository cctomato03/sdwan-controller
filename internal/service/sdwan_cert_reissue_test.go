package service

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/slackhq/nebula/cert"
	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
)

// mustSeedLegacyNodeCert 复现早期版本的错误签发：数据面证书只声明节点 VIP /32，
// 不含网络网段与子网，导致 tun.routes 无法被 vpn.networks 覆盖。
//
// 先吊销审批签出的正确证书，使该节点在该网络只剩这一张 issued 证书。
func mustSeedLegacyNodeCert(t *testing.T, svc *Service, tenantID, networkID, nodeID uint64, sn, vip string) *entity.SDWANCert {
	t.Helper()
	db := svc.Repo.DB
	pkiSvc := pki.New(db, svc.PKIKeyring)
	var approved []entity.SDWANCert
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ? AND kind = ? AND status = ?",
		tenantID, nodeID, networkID, pki.KindNebula, "issued").Find(&approved).Error; err != nil {
		t.Fatalf("查询已签发证书失败: %v", err)
	}
	for _, rec := range approved {
		if err := pkiSvc.Revoke(context.Background(), tenantID, rec.Serial, "legacy-fixture"); err != nil {
			t.Fatalf("吊销审批证书失败: %v", err)
		}
	}
	var ca entity.SDWANCA
	if err := db.Where("tenant_id = ? AND network_id = ? AND kind = ?", tenantID, networkID, pki.CAKindECDSA).
		Order("id ASC").Take(&ca).Error; err != nil {
		t.Fatalf("查询 CA 失败: %v", err)
	}
	issued, err := pkiSvc.Issue(context.Background(), pki.IssueRequest{
		TenantID:   tenantID,
		NetworkID:  networkID,
		CAID:       ca.ID,
		NodeID:     nodeID,
		Kind:       pki.KindNebula,
		CommonName: sn,
		Networks:   []string{vip + "/32"},
		Groups:     []string{"node"},
		Lifetime:   24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("签发旧版证书失败: %v", err)
	}
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", nodeID).
		Update("cert_serial", issued.Cert.Serial).Error; err != nil {
		t.Fatalf("写回旧证书序列号失败: %v", err)
	}
	return issued.Cert
}

// mustCertNetworks 解析证书 PEM 中的 Nebula 网络扩展。
func mustCertNetworks(t *testing.T, pem string) []string {
	t.Helper()
	parsed, _, err := cert.UnmarshalCertificateFromPEM([]byte(pem))
	if err != nil {
		t.Fatalf("解析 Nebula 证书失败: %v", err)
	}
	out := make([]string, 0, len(parsed.Networks()))
	for _, p := range parsed.Networks() {
		out = append(out, p.String())
	}
	return out
}

// setupSDWANLegacyCertFixture 构建一个已审批节点，并把其数据面证书替换成仅含 VIP /32 的旧证书。
func setupSDWANLegacyCertFixture(t *testing.T, cidr string) (*Service, *gorm.DB, *entity.SDWANNetwork, *entity.SDWANNode, *entity.SDWANCert, string) {
	t.Helper()
	svc, db := newSDWANNodeTestService(t)
	p := sdwanTestPrincipal(1)
	net, _, node, _, cred := mustCreateApprovedSDWANNode(t, svc, db, p, "SN-LEGACY", cidr)
	old := mustSeedLegacyNodeCert(t, svc, p.TenantID, net.ID, node.ID, node.SN, cred.VirtualIP)
	return svc, db, net, node, old, cred.VirtualIP
}

// TestSDWANLegacyCertNetworksReissuedOnRenew 回归：旧版仅 /32 证书在管理员续期时
// 必须走网段协商重签，否则永远无法自愈（pki.Renew 原样复制旧 networks）。
func TestSDWANLegacyCertNetworksReissuedOnRenew(t *testing.T) {
	svc, db, net, node, old, vip := setupSDWANLegacyCertFixture(t, "10.92.0.0/24")
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	renewed, err := svc.RenewSDWANNodeCert(ctx, node.ID, net.ID, 30*24*time.Hour, p)
	if err != nil {
		t.Fatalf("续期失败: %v", err)
	}
	if renewed.Serial == old.Serial {
		t.Fatalf("续期应产生新序列号，实际仍是 %s", old.Serial)
	}
	got := mustCertNetworks(t, renewed.CertPEM)
	// 旧 /32 证书必须被协商为 “VIP/32 + VIP/网络掩码位长” 的新口径。
	for _, want := range []string{vip + "/32", vip + "/24"} {
		if !slices.Contains(got, want) {
			t.Fatalf("重签证书缺少 %s，实际 %v", want, got)
		}
	}
	if renewed.VirtualIP != vip {
		t.Fatalf("重签凭据虚拟 IP 不一致: %s != %s", renewed.VirtualIP, vip)
	}

	var oldRow entity.SDWANCert
	if err := db.Where("tenant_id = ? AND serial = ?", p.TenantID, old.Serial).Take(&oldRow).Error; err != nil {
		t.Fatalf("查询旧证书失败: %v", err)
	}
	if oldRow.Status != "renewed" {
		t.Fatalf("旧证书应标记 renewed，实际 %s", oldRow.Status)
	}

	fresh, err := svc.GetSDWANNode(ctx, node.ID, p)
	if err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if fresh.CertSerial != renewed.Serial {
		t.Fatalf("节点证书序列号未更新: %s", fresh.CertSerial)
	}
}

// TestSDWANLegacyCertNetworksReissuedOnDeliver 回归：Agent 重新领取凭据时同样做网段
// 协商，旧版部署无需人工介入即可恢复数据面。
func TestSDWANLegacyCertNetworksReissuedOnDeliver(t *testing.T) {
	svc, db, net, node, old, vip := setupSDWANLegacyCertFixture(t, "10.93.0.0/24")
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	var before entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", p.TenantID, node.ID, net.ID).Take(&before).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}

	var creds []SDWANNodeCredential
	var identity *SDWANNodeCredential
	err := db.Transaction(func(tx *gorm.DB) error {
		var outErr error
		creds, identity, outErr = svc.collectSDWANNodeCredentials(ctx, tx, pki.New(tx, svc.PKIKeyring), p.TenantID, node)
		return outErr
	})
	if err != nil {
		t.Fatalf("领取凭据失败: %v", err)
	}
	if len(creds) != 1 {
		t.Fatalf("期望 1 张数据面证书，实际 %d", len(creds))
	}
	if identity == nil {
		t.Fatalf("应返回管理面证书")
	}
	cred := creds[0]
	if cred.Serial == old.Serial {
		t.Fatalf("领取时应重签新序列号，实际仍是 %s", old.Serial)
	}
	got := mustCertNetworks(t, cred.CertPEM)
	for _, want := range []string{vip + "/32", vip + "/24"} {
		if !slices.Contains(got, want) {
			t.Fatalf("重签证书缺少 %s，实际 %v", want, got)
		}
	}

	var oldRow entity.SDWANCert
	if err := db.Where("tenant_id = ? AND serial = ?", p.TenantID, old.Serial).Take(&oldRow).Error; err != nil {
		t.Fatalf("查询旧证书失败: %v", err)
	}
	if oldRow.Status != "renewed" {
		t.Fatalf("旧证书应标记 renewed，实际 %s", oldRow.Status)
	}
	var fresh entity.SDWANNode
	if err := db.Where("id = ?", node.ID).Take(&fresh).Error; err != nil {
		t.Fatalf("查询节点失败: %v", err)
	}
	if fresh.CertSerial != cred.Serial {
		t.Fatalf("节点证书序列号未更新: %s", fresh.CertSerial)
	}

	var after entity.SDWANNodeNetwork
	if err := db.Where("tenant_id = ? AND node_id = ? AND network_id = ?", p.TenantID, node.ID, net.ID).Take(&after).Error; err != nil {
		t.Fatalf("查询绑定失败: %v", err)
	}
	if after.ConfigVersion <= before.ConfigVersion {
		t.Fatalf("重签应使配置版本自增，%d -> %d", before.ConfigVersion, after.ConfigVersion)
	}

	// 一致后再次领取不应再重签（幂等）。
	err = db.Transaction(func(tx *gorm.DB) error {
		var outErr error
		again, _, e := svc.collectSDWANNodeCredentials(ctx, tx, pki.New(tx, svc.PKIKeyring), p.TenantID, node)
		if e != nil {
			return e
		}
		if len(again) != 1 || again[0].Serial != cred.Serial {
			outErr = fmt.Errorf("一致证书不应重复重签: %+v", again)
		}
		return outErr
	})
	if err != nil {
		t.Fatalf("二次领取失败: %v", err)
	}
}
