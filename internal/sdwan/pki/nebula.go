package pki

import (
	"fmt"
	"net/netip"
	"time"

	"github.com/slackhq/nebula/cert"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// createNebulaCA 生成虚拟网络独立 CA（Nebula P-256，自签名）。
//
// 指标 13：每个虚拟网络拥有独立的 CA/证书/私钥；CA 不限制子网，
// 具体隔离由每个网络的 CA 域自然形成。
func createNebulaCA(rec *entity.SDWANCA, privRaw, pubRaw []byte) (string, error) {
	tbs := &cert.TBSCertificate{
		Version:   cert.Version2,
		Name:      rec.Name,
		IsCA:      true,
		NotBefore: derefTime(rec.NotBefore),
		NotAfter:  derefTime(rec.NotAfter),
		PublicKey: pubRaw,
		Curve:     cert.Curve_P256,
	}
	// signer 为 nil 表示自签名；Nebula 要求自签名证书 IsCA=true。
	c, err := tbs.Sign(nil, cert.Curve_P256, privRaw)
	if err != nil {
		return "", fmt.Errorf("签发 Nebula CA 失败: %w", err)
	}
	pemBytes, err := c.MarshalPEM()
	if err != nil {
		return "", fmt.Errorf("序列化 Nebula CA 失败: %w", err)
	}
	return string(pemBytes), nil
}

// issueNebulaLeaf 签发 Nebula 主机证书。
//
// networks 为该节点在虚拟网络中的地址/网段（已规范化、排序）；
// groups 用于防火墙策略的分组匹配（指标 28 ABAC/CBAC）。
func issueNebulaLeaf(ca *entity.SDWANCA, caKey []byte, name, serial string, networks []netip.Prefix, groups []string, notBefore, notAfter time.Time) (*certResult, error) {
	caCert, _, err := cert.UnmarshalCertificateFromPEM([]byte(ca.CertPEM))
	if err != nil {
		return nil, fmt.Errorf("解析 Nebula CA 证书失败: %w", err)
	}
	if !caCert.IsCA() {
		return nil, fmt.Errorf("CA 证书未标记为 CA: %s", ca.Name)
	}

	privRaw, pubRaw, err := generateP256Key()
	if err != nil {
		return nil, err
	}
	tbs := &cert.TBSCertificate{
		Version:   cert.Version2,
		Name:      name,
		Networks:  networks,
		Groups:    groups,
		IsCA:      false,
		NotBefore: notBefore,
		NotAfter:  notAfter,
		PublicKey: pubRaw,
		Curve:     cert.Curve_P256,
	}
	// signer = CA 证书，key = CA 私钥原始标量。
	c, err := tbs.Sign(caCert, cert.Curve_P256, caKey)
	if err != nil {
		return nil, fmt.Errorf("签发 Nebula 主机证书失败: %w", err)
	}
	if err := c.VerifyPrivateKey(cert.Curve_P256, privRaw); err != nil {
		return nil, fmt.Errorf("Nebula 主机证书与私钥不匹配: %w", err)
	}
	certPEM, err := c.MarshalPEM()
	if err != nil {
		return nil, fmt.Errorf("序列化 Nebula 主机证书失败: %w", err)
	}
	fingerprint, err := c.Fingerprint()
	if err != nil {
		return nil, fmt.Errorf("计算 Nebula 证书指纹失败: %w", err)
	}
	keyPEM := cert.MarshalPrivateKeyToPEM(cert.Curve_P256, privRaw)
	return &certResult{
		Serial:      serial,
		CertPEM:     string(certPEM),
		KeyPEM:      string(keyPEM),
		KeyStore:    privRaw,
		Fingerprint: fingerprint,
		Networks:    prefixStrings(networks),
	}, nil
}
