package pki

import (
	"crypto/rand"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"time"

	"github.com/tjfoc/gmsm/sm2"
	gmx509 "github.com/tjfoc/gmsm/x509"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// 本文件实现国密 SM2/SM3 的管理通道证书（指标 10/11）。
//
// 边界说明：Nebula 数据面原生使用 Curve25519 / ECDSA P-256，无法承载 SM2；
// 因此 SM2 证书只用于管理通道（mTLS 服务端/客户端身份），
// 数据面隔离由每个虚拟网络独立的 Nebula CA 保证。
// 如需国密隧道，可在管理通道之上再做 SM4 应用层加密（见 internal/sdwan/crypto）。

// generateSM2Key 生成 SM2 私钥。
func generateSM2Key() (*sm2.PrivateKey, error) {
	priv, err := sm2.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成 SM2 密钥失败: %w", err)
	}
	return priv, nil
}

// encodeSM2PrivateKey 把 SM2 私钥编码为 PKCS#8 DER 与 PEM 文本。
func encodeSM2PrivateKey(priv *sm2.PrivateKey) (der []byte, pemText string, err error) {
	der, err = gmx509.MarshalSm2PrivateKey(priv, nil)
	if err != nil {
		return nil, "", fmt.Errorf("编码 SM2 私钥失败: %w", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return der, string(block), nil
}

// loadSM2PrivateKey 从 PKCS#8 DER 解析 SM2 私钥。
func loadSM2PrivateKey(der []byte) (*sm2.PrivateKey, error) {
	priv, err := gmx509.ParsePKCS8UnecryptedPrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("解析 SM2 私钥失败: %w", err)
	}
	return priv, nil
}

// createSM2CA 生成 SM2 自签名 CA（SM3 签名）。
func createSM2CA(rec *entity.SDWANCA, priv *sm2.PrivateKey) (string, error) {
	serial, err := serialNumber(rec.Serial)
	if err != nil {
		return "", err
	}
	tmpl := &gmx509.Certificate{
		SerialNumber:          serial,
		Subject:               orgName(rec.Name, rec.Subject),
		NotBefore:             derefTime(rec.NotBefore),
		NotAfter:              derefTime(rec.NotAfter),
		SignatureAlgorithm:    gmx509.SM2WithSM3,
		KeyUsage:              gmx509.KeyUsageDigitalSignature | gmx509.KeyUsageCertSign | gmx509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	der, err := gmx509.CreateCertificate(tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", fmt.Errorf("签发 SM2 CA 失败: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

// issueSM2Leaf 签发 SM2 终端证书（管理通道 mTLS）。
func issueSM2Leaf(ca *entity.SDWANCA, caKey []byte, cn, serial, org string, ips, dnsNames []string, notBefore, notAfter time.Time) (*certResult, error) {
	caCert, err := parseSM2PEM(ca.CertPEM)
	if err != nil {
		return nil, fmt.Errorf("解析 SM2 CA 证书失败: %w", err)
	}
	if !caCert.IsCA {
		return nil, fmt.Errorf("CA 证书未标记为 CA: %s", ca.Name)
	}
	caPriv, err := loadSM2PrivateKey(caKey)
	if err != nil {
		return nil, err
	}
	serialNum, err := serialNumber(serial)
	if err != nil {
		return nil, err
	}
	parsedIPs, err := parseIPList(ips)
	if err != nil {
		return nil, err
	}
	priv, err := generateSM2Key()
	if err != nil {
		return nil, err
	}
	tmpl := &gmx509.Certificate{
		SerialNumber:       serialNum,
		Subject:            orgName(cn, org),
		NotBefore:          notBefore,
		NotAfter:           notAfter,
		SignatureAlgorithm: gmx509.SM2WithSM3,
		KeyUsage:           gmx509.KeyUsageDigitalSignature | gmx509.KeyUsageKeyEncipherment,
		ExtKeyUsage:        []gmx509.ExtKeyUsage{gmx509.ExtKeyUsageServerAuth, gmx509.ExtKeyUsageClientAuth},
		IPAddresses:        parsedIPs,
		DNSNames:           dnsNames,
	}
	der, err := gmx509.CreateCertificate(tmpl, caCert, &priv.PublicKey, caPriv)
	if err != nil {
		return nil, fmt.Errorf("签发 SM2 终端证书失败: %w", err)
	}
	leaf, err := gmx509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("解析新签发的 SM2 证书失败: %w", err)
	}
	if err := leaf.CheckSignatureFrom(caCert); err != nil {
		return nil, fmt.Errorf("SM2 证书签名校验失败: %w", err)
	}
	keyDER, keyPEM, err := encodeSM2PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return &certResult{
		Serial:      serial,
		CertPEM:     string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM:      keyPEM,
		KeyStore:    keyDER,
		Fingerprint: fingerprintDER(der),
		Networks:    append([]string(nil), ips...),
	}, nil
}

// parseSM2PEM 解析 PEM 编码的 SM2 证书。
func parseSM2PEM(text string) (*gmx509.Certificate, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, fmt.Errorf("PEM 解码失败")
	}
	return gmx509.ParseCertificate(block.Bytes)
}

// orgName 构造 pkix.Name（CN + 可选 O）。
func orgName(cn, org string) pkix.Name {
	name := pkix.Name{CommonName: cn}
	if orgs := splitList(org); len(orgs) > 0 {
		name.Organization = orgs
	}
	return name
}
