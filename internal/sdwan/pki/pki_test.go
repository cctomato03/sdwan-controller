package pki

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/slackhq/nebula/cert"
	"github.com/tjfoc/gmsm/sm2"
	gmx509 "github.com/tjfoc/gmsm/x509"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// TestService 覆盖 PKI 层的关键路径：CA 幂等创建、三类证书签发与校验、
// 续期、吊销、黑名单、身份/地址绑定、租户隔离与私钥解密。

func newTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pki.db")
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
	if err := db.AutoMigrate(&entity.SDWANCA{}, &entity.SDWANCert{}, &entity.SDWANNodeIdentity{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	kr, err := NewKeyring("test-pki-secret")
	if err != nil {
		t.Fatalf("创建密钥环失败: %v", err)
	}
	return New(db, kr), db
}

func requireCode(t *testing.T, err error, want int) {
	t.Helper()
	if err == nil {
		t.Fatalf("期望错误码 %d，实际 nil", want)
	}
	var ae *errs.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("期望 AppError(%d)，实际 %T: %v", want, err, err)
	}
	if ae.Code != want {
		t.Fatalf("期望错误码 %d，实际 %d: %v", want, ae.Code, err)
	}
}

func TestKeyringRoundTrip(t *testing.T) {
	kr, err := NewKeyring("secret-a")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("nebula-private-key-material")
	enc, err := kr.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if enc == string(plain) {
		t.Fatal("密文与明文相同，加密未生效")
	}
	got, err := kr.Open(enc)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(plain) {
		t.Fatalf("解密结果不一致: %q", got)
	}

	other, _ := NewKeyring("secret-b")
	if _, err := other.Open(enc); err == nil {
		t.Fatal("使用错误密钥环解密应失败")
	}
	if _, err := NewKeyring(""); err == nil {
		t.Fatal("空密钥应被拒绝")
	}
}

func TestEnsureCAIdempotentAndNebulaLeaf(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()

	ca, err := svc.EnsureCA(ctx, CARequest{TenantID: 1, NetworkID: 10})
	if err != nil {
		t.Fatalf("创建网络 CA 失败: %v", err)
	}
	if ca.Kind != CAKindECDSA || ca.NetworkID != 10 {
		t.Fatalf("CA 属性不符: kind=%s network=%d", ca.Kind, ca.NetworkID)
	}
	again, err := svc.EnsureCA(ctx, CARequest{TenantID: 1, NetworkID: 10})
	if err != nil {
		t.Fatalf("重复创建 CA 失败: %v", err)
	}
	if again.ID != ca.ID {
		t.Fatalf("EnsureCA 应幂等，期望 ID=%d，实际 %d", ca.ID, again.ID)
	}

	// 网络数据面 CA 禁止使用 SM2。
	if _, err := svc.EnsureCA(ctx, CARequest{TenantID: 1, NetworkID: 11, Kind: CAKindSM2}); err == nil {
		t.Fatal("网络 CA 使用 SM2 应被拒绝")
	}

	issued, err := svc.Issue(ctx, IssueRequest{
		TenantID:   1,
		NetworkID:  10,
		NodeID:     100,
		CommonName: "node-100",
		Networks:   []string{"10.10.0.5/32", "10.10.1.0/24"},
		Groups:     []string{" role=relay ", "site=a", "role=relay"},
	})
	if err != nil {
		t.Fatalf("签发 Nebula 证书失败: %v", err)
	}
	if issued.Cert.Kind != KindNebula || issued.Cert.CAID != ca.ID {
		t.Fatalf("证书记录属性不符: %+v", issued.Cert)
	}
	if got := issued.Cert.Networks; got != "10.10.0.5/32,10.10.1.0/24" {
		t.Fatalf("证书地址段未规范化: %s", got)
	}
	if got := issued.Cert.Groups; got != "role=relay,site=a" {
		t.Fatalf("证书分组未规范化: %s", got)
	}

	parsed, _, err := cert.UnmarshalCertificateFromPEM([]byte(issued.CertPEM))
	if err != nil {
		t.Fatalf("解析 Nebula 证书失败: %v", err)
	}
	if parsed.Name() != "node-100" || parsed.IsCA() {
		t.Fatalf("证书名称/CA 标记异常: name=%s isCA=%v", parsed.Name(), parsed.IsCA())
	}
	if parsed.Curve() != cert.Curve_P256 {
		t.Fatalf("证书曲线异常: %v", parsed.Curve())
	}
	if len(parsed.Networks()) != 2 || parsed.Networks()[0] != netip.MustParsePrefix("10.10.0.5/32") {
		t.Fatalf("证书地址段异常: %v", parsed.Networks())
	}
	if len(parsed.Groups()) != 2 {
		t.Fatalf("证书分组数量异常: %v", parsed.Groups())
	}
	caParsed, _, err := cert.UnmarshalCertificateFromPEM([]byte(ca.CertPEM))
	if err != nil {
		t.Fatalf("解析 Nebula CA 失败: %v", err)
	}
	if parsed.Issuer() != mustFingerprint(t, caParsed) {
		t.Fatal("证书 issuer 与 CA 指纹不一致")
	}

	privRaw, _, curve, err := cert.UnmarshalPrivateKeyFromPEM([]byte(issued.KeyPEM))
	if err != nil {
		t.Fatalf("解析私钥失败: %v", err)
	}
	if curve != cert.Curve_P256 {
		t.Fatalf("私钥曲线异常: %v", curve)
	}
	if err := parsed.VerifyPrivateKey(curve, privRaw); err != nil {
		t.Fatalf("私钥与证书不匹配: %v", err)
	}

	keyPEM, err := svc.PrivateKeyPEM(ctx, 1, issued.Cert.Serial)
	if err != nil {
		t.Fatalf("解密私钥失败: %v", err)
	}
	if keyPEM != issued.KeyPEM {
		t.Fatal("解密后的私钥与签发时不一致")
	}

	blocked, err := svc.Blocklist(ctx, 10)
	if err != nil {
		t.Fatalf("查询黑名单失败: %v", err)
	}
	if len(blocked) != 0 {
		t.Fatalf("未吊销时黑名单应为空: %v", blocked)
	}
}

func TestMgmtCertVerifyNodeIdentityAndRevoke(t *testing.T) {
	svc, db := newTestService(t)
	ctx := context.Background()

	ca, err := svc.EnsureCA(ctx, CARequest{TenantID: 1, NetworkID: 0, Kind: CAKindECDSA})
	if err != nil {
		t.Fatalf("创建管理 CA 失败: %v", err)
	}
	issued, err := svc.Issue(ctx, IssueRequest{
		TenantID:   1,
		NodeID:     42,
		Kind:       KindMgmt,
		CommonName: "agent-42",
		IPs:        []string{"10.1.2.3", "fd00::1"},
		DNSNames:   []string{"agent-42.sdwan.local"},
	})
	if err != nil {
		t.Fatalf("签发管理通道证书失败: %v", err)
	}
	if issued.Cert.NetworkID != 0 {
		t.Fatalf("管理通道证书不应归属虚拟网络: %d", issued.Cert.NetworkID)
	}

	leaf := parseX509(t, issued.CertPEM)
	caCert := parseX509(t, ca.CertPEM)
	if err := leaf.CheckSignatureFrom(caCert); err != nil {
		t.Fatalf("证书签名校验失败: %v", err)
	}
	if len(leaf.IPAddresses) != 2 || leaf.IPAddresses[0].String() != "10.1.2.3" {
		t.Fatalf("IP SAN 异常: %v", leaf.IPAddresses)
	}
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "agent-42.sdwan.local" {
		t.Fatalf("DNS SAN 异常: %v", leaf.DNSNames)
	}
	block, _ := pem.Decode([]byte(issued.KeyPEM))
	if block == nil {
		t.Fatal("私钥 PEM 解码失败")
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("解析私钥失败: %v", err)
	}
	signer, ok := keyAny.(crypto.Signer)
	if !ok {
		t.Fatalf("私钥未实现 crypto.Signer: %T", keyAny)
	}
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		t.Fatalf("证书公钥类型异常: %T", leaf.PublicKey)
	}
	if !pub.Equal(signer.Public()) {
		t.Fatal("管理通道证书与私钥不匹配")
	}

	// 节点身份凭证应自动落库。
	var identity entity.SDWANNodeIdentity
	if err := db.Where("tenant_id = ? AND node_id = ? AND kind = ?", 1, 42, CAKindECDSA).Take(&identity).Error; err != nil {
		t.Fatalf("节点身份未落库: %v", err)
	}
	if identity.Serial != issued.Cert.Serial || identity.Status != "active" {
		t.Fatalf("节点身份属性异常: %+v", identity)
	}

	if _, err := svc.VerifyNodeCert(ctx, 1, issued.Cert.Serial, 42, []string{"10.1.2.3"}); err != nil {
		t.Fatalf("节点证书校验应通过: %v", err)
	}
	_, err = svc.VerifyNodeCert(ctx, 1, issued.Cert.Serial, 43, nil)
	requireCode(t, err, errs.ErrIdentityMismatch.Code)
	_, err = svc.VerifyNodeCert(ctx, 1, issued.Cert.Serial, 42, []string{"10.9.9.9"})
	requireCode(t, err, errs.ErrCertMismatch.Code)

	if err := svc.Revoke(ctx, 1, issued.Cert.Serial, "测试吊销"); err != nil {
		t.Fatalf("吊销失败: %v", err)
	}
	// 幂等。
	if err := svc.Revoke(ctx, 1, issued.Cert.Serial, "重复吊销"); err != nil {
		t.Fatalf("重复吊销应幂等: %v", err)
	}
	_, err = svc.Verify(ctx, 1, issued.Cert.Serial)
	requireCode(t, err, errs.ErrCertRevoked.Code)
	if _, err := svc.PrivateKeyPEM(ctx, 1, issued.Cert.Serial); err == nil {
		t.Fatal("吊销后不应再下发私钥")
	}
	if err := db.Where("id = ?", identity.ID).Take(&identity).Error; err != nil {
		t.Fatal(err)
	}
	if identity.Status != "revoked" {
		t.Fatalf("吊销后节点身份状态应为 revoked: %s", identity.Status)
	}
}

func TestSM2Cert(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()

	ca, err := svc.EnsureCA(ctx, CARequest{TenantID: 1, Kind: CAKindSM2, Subject: "Showye"})
	if err != nil {
		t.Fatalf("创建 SM2 CA 失败: %v", err)
	}
	if ca.Kind != CAKindSM2 {
		t.Fatalf("CA 类型异常: %s", ca.Kind)
	}
	issued, err := svc.Issue(ctx, IssueRequest{
		TenantID:     1,
		Kind:         KindSM2,
		CommonName:   "sm2-agent",
		Organization: "Showye",
		IPs:          []string{"10.2.0.9"},
	})
	if err != nil {
		t.Fatalf("签发 SM2 证书失败: %v", err)
	}

	leaf := parseSM2(t, issued.CertPEM)
	caCert := parseSM2(t, ca.CertPEM)
	if err := leaf.CheckSignatureFrom(caCert); err != nil {
		t.Fatalf("SM2 证书签名校验失败: %v", err)
	}
	if leaf.Subject.CommonName != "sm2-agent" {
		t.Fatalf("SM2 证书 CN 异常: %s", leaf.Subject.CommonName)
	}
	if len(leaf.IPAddresses) != 1 || leaf.IPAddresses[0].String() != "10.2.0.9" {
		t.Fatalf("SM2 证书 IP SAN 异常: %v", leaf.IPAddresses)
	}
	block, _ := pem.Decode([]byte(issued.KeyPEM))
	if block == nil {
		t.Fatal("SM2 私钥 PEM 解码失败")
	}
	priv, err := gmx509.ParsePKCS8UnecryptedPrivateKey(block.Bytes)
	if err != nil {
		t.Fatalf("解析 SM2 私钥失败: %v", err)
	}
	pub, ok := leaf.PublicKey.(*sm2.PublicKey)
	if !ok {
		// gmsm 解析 SM2 证书时可能返回标准库的 *ecdsa.PublicKey（P256Sm2 曲线）。
		ecPub, isEC := leaf.PublicKey.(*ecdsa.PublicKey)
		if !isEC {
			t.Fatalf("SM2 证书公钥类型异常: %T", leaf.PublicKey)
		}
		if ecPub.X.Cmp(priv.PublicKey.X) != 0 || ecPub.Y.Cmp(priv.PublicKey.Y) != 0 {
			t.Fatal("SM2 证书与私钥不匹配")
		}
		return
	}
	if pub.X.Cmp(priv.PublicKey.X) != 0 || pub.Y.Cmp(priv.PublicKey.Y) != 0 {
		t.Fatal("SM2 证书与私钥不匹配")
	}
}

func TestRenewAndTenantIsolation(t *testing.T) {
	svc, db := newTestService(t)
	ctx := context.Background()

	ca, err := svc.EnsureCA(ctx, CARequest{TenantID: 1, NetworkID: 20})
	if err != nil {
		t.Fatal(err)
	}
	// 跨租户不得使用他人 CA。
	_, err = svc.Issue(ctx, IssueRequest{
		TenantID:   2,
		NetworkID:  20,
		CommonName: "intruder",
		Networks:   []string{"10.20.0.2/32"},
	})
	requireCode(t, err, errs.ErrCANotFound.Code)

	first, err := svc.Issue(ctx, IssueRequest{
		TenantID:   1,
		NetworkID:  20,
		CommonName: "node-a",
		Networks:   []string{"10.20.0.2/32"},
	})
	if err != nil {
		t.Fatal(err)
	}
	renewed, err := svc.Renew(ctx, 1, first.Cert.Serial, 0)
	if err != nil {
		t.Fatalf("续期失败: %v", err)
	}
	if renewed.Cert.Serial == first.Cert.Serial {
		t.Fatal("续期应生成新的序列号")
	}
	if renewed.Cert.RenewedFrom != first.Cert.Serial {
		t.Fatalf("续期来源未记录: %s", renewed.Cert.RenewedFrom)
	}
	if renewed.Cert.CAID != ca.ID {
		t.Fatalf("续期应沿用原 CA: %d != %d", renewed.Cert.CAID, ca.ID)
	}
	if got := renewed.Cert.Networks; got != "10.20.0.2/32" {
		t.Fatalf("续期地址段异常: %s", got)
	}

	var old entity.SDWANCert
	if err := db.Where("serial = ?", first.Cert.Serial).Take(&old).Error; err != nil {
		t.Fatal(err)
	}
	if old.Status != "renewed" {
		t.Fatalf("旧证书状态应为 renewed: %s", old.Status)
	}

	// 被续期替代的旧证书不可再用于校验或取私钥。
	_, err = svc.Verify(ctx, 1, first.Cert.Serial)
	requireCode(t, err, errs.ErrCertRevoked.Code)
	if _, err := svc.PrivateKeyPEM(ctx, 1, first.Cert.Serial); err == nil {
		t.Fatal("已续期证书不应再下发私钥")
	}
	// 新证书仍有效。
	if _, err := svc.Verify(ctx, 1, renewed.Cert.Serial); err != nil {
		t.Fatalf("续期后的新证书应校验通过: %v", err)
	}

	// 已续期证书不能再续期。
	_, err = svc.Renew(ctx, 1, first.Cert.Serial, 0)
	requireCode(t, err, errs.ErrBadRequest.Code)

	// 续期后的证书可正常解析。
	parsed, _, err := cert.UnmarshalCertificateFromPEM([]byte(renewed.CertPEM))
	if err != nil {
		t.Fatalf("续期证书解析失败: %v", err)
	}
	if parsed.Name() != "node-a" {
		t.Fatalf("续期证书名称异常: %s", parsed.Name())
	}
}

func TestCertCoversNetworks(t *testing.T) {
	if err := certCoversNetworks([]string{"10.0.0.0/24"}, []string{"10.0.0.7", "10.0.0.0/28"}); err != nil {
		t.Fatalf("应覆盖在范围内地址: %v", err)
	}
	if err := certCoversNetworks([]string{"10.0.0.0/24"}, []string{"10.0.1.1"}); err == nil {
		t.Fatal("范围外地址应被拒绝")
	}
	if err := certCoversNetworks([]string{"10.0.0.5/32"}, []string{"10.0.0.0/24"}); err == nil {
		t.Fatal("证书声明的 /32 不应覆盖更宽的 /24")
	}
}

func mustFingerprint(t *testing.T, c cert.Certificate) string {
	t.Helper()
	fp, err := c.Fingerprint()
	if err != nil {
		t.Fatalf("计算指纹失败: %v", err)
	}
	return fp
}

func parseX509(t *testing.T, text string) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		t.Fatal("证书 PEM 解码失败")
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("解析 X.509 证书失败: %v", err)
	}
	return c
}

func parseSM2(t *testing.T, text string) *gmx509.Certificate {
	t.Helper()
	c, err := parseSM2PEM(text)
	if err != nil {
		t.Fatalf("解析 SM2 证书失败: %v", err)
	}
	return c
}

// TestKeyringSM4RoundTrip 验证 SM4-GCM 落库加密与 AES/SM4 历史密文互解。
func TestKeyringSM4RoundTrip(t *testing.T) {
	aesKR, err := NewKeyringWithAlgorithm("secret-sm4", "aes")
	if err != nil {
		t.Fatal(err)
	}
	sm4KR, err := NewKeyringWithAlgorithm("secret-sm4", "sm4")
	if err != nil {
		t.Fatal(err)
	}
	if sm4KR.Algorithm() != "sm4" || aesKR.Algorithm() != "aes" {
		t.Fatalf("算法标识不正确: %s / %s", aesKR.Algorithm(), sm4KR.Algorithm())
	}

	plain := []byte("sm2-private-key-material")
	enc, err := sm4KR.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if enc == string(plain) {
		t.Fatal("SM4 密文与明文相同")
	}
	// 同一密钥派生下，AES keyring 也应能按版本号解开 SM4 密文（切换算法后可读历史）
	got, err := aesKR.Open(enc)
	if err != nil {
		t.Fatalf("AES keyring 读取 SM4 密文失败: %v", err)
	}
	if string(got) != string(plain) {
		t.Fatalf("SM4 解密结果不一致: %q", got)
	}

	// AES 写入、SM4 读取
	encAES, err := aesKR.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := sm4KR.Open(encAES); err != nil || string(got) != string(plain) {
		t.Fatalf("SM4 keyring 读取 AES 密文失败: %v", err)
	}

	other, _ := NewKeyringWithAlgorithm("other-secret", "sm4")
	if _, err := other.Open(enc); err == nil {
		t.Fatal("错误密钥应解密失败")
	}
	if _, err := NewKeyringWithAlgorithm("secret", "des"); err == nil {
		t.Fatal("不支持的算法应被拒绝")
	}
}
