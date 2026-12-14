package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// 本文件实现管理通道使用的标准 X.509（ECDSA P-256）CA/终端证书。
//
// 数据面（Nebula 隧道）使用 nebula.go 中的 Nebula 私有证书格式；
// 管理通道与业务数据面彻底分离（指标 12/39），两者互不复用密钥。

// generateECDSAKey 生成 P-256 私钥。
func generateECDSAKey() (*ecdsa.PrivateKey, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("生成 ECDSA P-256 密钥失败: %w", err)
	}
	return priv, nil
}

// encodeECDSAPrivateKey 把私钥编码为 PKCS#8 DER 与 PEM 文本。
func encodeECDSAPrivateKey(priv *ecdsa.PrivateKey) (der []byte, pemText string, err error) {
	der, err = x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, "", fmt.Errorf("编码 ECDSA 私钥失败: %w", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return der, string(block), nil
}

// loadECDSAPrivateKey 从 PKCS#8 DER 解析 ECDSA 私钥。
func loadECDSAPrivateKey(der []byte) (*ecdsa.PrivateKey, error) {
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("解析 ECDSA 私钥失败: %w", err)
	}
	priv, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("私钥类型不是 ECDSA: %T", key)
	}
	return priv, nil
}

// createX509CA 生成标准 X.509 自签名 CA（ECDSA P-256）。
func createX509CA(rec *entity.SDWANCA, priv *ecdsa.PrivateKey) (string, error) {
	serial, err := serialNumber(rec.Serial)
	if err != nil {
		return "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: rec.Name, Organization: orgList(rec.Subject)},
		NotBefore:             derefTime(rec.NotBefore),
		NotAfter:              derefTime(rec.NotAfter),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", fmt.Errorf("签发 X.509 CA 失败: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

// issueX509Leaf 签发标准 X.509 终端证书（管理通道 mTLS）。
func issueX509Leaf(ca *entity.SDWANCA, caKey []byte, cn, serial, org string, ips, dnsNames []string, notBefore, notAfter time.Time) (*certResult, error) {
	caCert, err := parseX509PEM(ca.CertPEM)
	if err != nil {
		return nil, fmt.Errorf("解析 X.509 CA 证书失败: %w", err)
	}
	if !caCert.IsCA {
		return nil, fmt.Errorf("CA 证书未标记为 CA: %s", ca.Name)
	}
	caPriv, err := loadECDSAPrivateKey(caKey)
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
	priv, err := generateECDSAKey()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serialNum,
		Subject:      pkix.Name{CommonName: cn, Organization: orgList(org)},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:  parsedIPs,
		DNSNames:     dnsNames,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &priv.PublicKey, caPriv)
	if err != nil {
		return nil, fmt.Errorf("签发 X.509 终端证书失败: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("解析新签发的 X.509 证书失败: %w", err)
	}
	if err := leaf.CheckSignatureFrom(caCert); err != nil {
		return nil, fmt.Errorf("X.509 证书签名校验失败: %w", err)
	}
	keyDER, keyPEM, err := encodeECDSAPrivateKey(priv)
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

// parseX509PEM 解析 PEM 编码的 X.509 证书。
func parseX509PEM(text string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, fmt.Errorf("PEM 解码失败")
	}
	return x509.ParseCertificate(block.Bytes)
}

// parseIPList 把字符串 IP 列表解析为 net.IP，忽略空白项。
func parseIPList(items []string) ([]net.IP, error) {
	out := make([]net.IP, 0, len(items))
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, fmt.Errorf("非法 IP 地址 %q", s)
		}
		out = append(out, ip)
	}
	return out, nil
}

// orgList 把组织字段拆分为 x509 的 Organization 列表。
func orgList(org string) []string {
	out := splitList(org)
	if len(out) == 0 {
		return nil
	}
	return out
}
