package bootstrap

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/repository"
)

// controllerMTLS 管理通道双向 TLS 的运行期材料。
type controllerMTLS struct {
	config  *tls.Config
	caPEM   []byte
	cacheMu sync.Mutex
	// cache 按 30s TTL 缓存客户端 CA 池：新审批节点的 mgmt CA 无需重启即可生效。
	cachedAt  time.Time
	cachedCA  *x509.CertPool
	repo      *repository.Repo
	extraFile string
}

// buildControllerMTLS 构造管理通道 TLS 配置：
//   - 服务端证书：配置了 cert/key 则加载，否则自动生成 CA + 服务端证书并持久化；
//   - 客户端 CA：动态汇总所有租户有效的管理面 CA（mgmt），支持配置额外 CA 文件；
//   - 客户端证书：RequireAndVerifyClientCert（双向认证）。
func buildControllerMTLS(_ context.Context, repo *repository.Repo, cfg *config.Config) (*controllerMTLS, error) {
	m := cfg.SDWAN.Controller.MTLS
	dir := filepath.Join(cfg.SDWAN.DataDir, "controller-mtls")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建 mTLS 目录失败: %w", err)
	}

	var cert tls.Certificate
	var caPEM []byte
	var err error
	if strings.TrimSpace(m.CertFile) != "" && strings.TrimSpace(m.KeyFile) != "" {
		cert, err = tls.LoadX509KeyPair(m.CertFile, m.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("加载 mTLS 服务端证书失败: %w", err)
		}
		if m.ServerCAFile != "" {
			caPEM, err = os.ReadFile(m.ServerCAFile)
			if err != nil {
				return nil, fmt.Errorf("读取 mTLS 服务端 CA 失败: %w", err)
			}
		}
	} else {
		cert, caPEM, err = ensureSelfSignedServerCert(dir, m.Hosts, cfg)
		if err != nil {
			return nil, err
		}
	}

	out := &controllerMTLS{repo: repo, extraFile: m.ClientCAFile, caPEM: caPEM}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		// 每个握手按需取客户端 CA 池：审批后新建的 mgmt CA 不需要重启控制器。
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			pool, err := out.clientCAPool()
			if err != nil {
				return nil, err
			}
			return &tls.Config{
				MinVersion:   tls.VersionTLS12,
				Certificates: []tls.Certificate{cert},
				ClientAuth:   tls.RequireAndVerifyClientCert,
				ClientCAs:    pool,
			}, nil
		},
	}
	out.config = tlsCfg
	return out, nil
}

// clientCAPool 汇总 mgmt CA + 可选的额外 CA 文件，30 秒缓存。
func (m *controllerMTLS) clientCAPool() (*x509.CertPool, error) {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	if m.cachedCA != nil && time.Since(m.cachedAt) < 30*time.Second {
		return m.cachedCA, nil
	}
	pool := x509.NewCertPool()
	if m.extraFile != "" {
		raw, err := os.ReadFile(m.extraFile)
		if err != nil {
			return nil, fmt.Errorf("读取 mTLS 客户端 CA 文件失败: %w", err)
		}
		pool.AppendCertsFromPEM(raw)
	}
	var rows []entity.SDWANCA
	if err := m.repo.DB.WithContext(context.Background()).
		Where("network_id = 0 AND status = ? AND cert_pem <> '' AND COALESCE(deleted, 0) = 0", "active").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("加载管理面 CA 失败: %w", err)
	}
	for i := range rows {
		// 只接受标准 x509（ECDSA mgmt）；SM2 证书由 gmx509 解析，不能用于 TLS 客户端校验。
		if block, _ := pem.Decode([]byte(rows[i].CertPEM)); block != nil {
			if _, err := x509.ParseCertificate(block.Bytes); err == nil {
				pool.AppendCertsFromPEM([]byte(rows[i].CertPEM))
			}
		}
	}
	m.cachedCA, m.cachedAt = pool, time.Now()
	return pool, nil
}

// ensureSelfSignedServerCert 生成并持久化管理通道服务端证书。
// 返回服务端证书与用于校验它的 CA PEM（下发给 Agent）。
func ensureSelfSignedServerCert(dir string, hosts []string, cfg *config.Config) (tls.Certificate, []byte, error) {
	caCertPath := filepath.Join(dir, "ca.crt")
	caKeyPath := filepath.Join(dir, "ca.key")
	certPath := filepath.Join(dir, "server.crt")
	keyPath := filepath.Join(dir, "server.key")

	if certPEM, err := os.ReadFile(certPath); err == nil {
		if keyPEM, err := os.ReadFile(keyPath); err == nil {
			if caPEM, err := os.ReadFile(caCertPath); err == nil {
				cert, err := tls.X509KeyPair(certPEM, keyPEM)
				if err == nil {
					return cert, caPEM, nil
				}
			}
		}
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("生成 mTLS CA 密钥失败: %w", err)
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber:          mustSerial(),
		Subject:               pkix.Name{CommonName: "SD-WAN Controller mTLS CA", Organization: []string{"SD-WAN"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("签发 mTLS CA 失败: %w", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caKeyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("编码 mTLS CA 私钥失败: %w", err)
	}
	caKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: caKeyDER})

	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("生成 mTLS 服务端密钥失败: %w", err)
	}
	sans := map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}
	if hostname, err := os.Hostname(); err == nil {
		sans[hostname] = true
	}
	if u, err := urlHostname(cfg.SDWAN.PublicURL); err == nil && u != "" {
		sans[u] = true
	}
	for _, h := range hosts {
		if h = strings.TrimSpace(h); h != "" {
			sans[h] = true
		}
	}
	tmpl := &x509.Certificate{
		SerialNumber: mustSerial(),
		Subject:      pkix.Name{CommonName: "SD-WAN Controller", Organization: []string{"SD-WAN"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(5, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for h := range sans {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, tmpl, caTmpl, &serverKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("签发 mTLS 服务端证书失败: %w", err)
	}
	serverKeyDER, err := x509.MarshalECPrivateKey(serverKey)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("编码 mTLS 服务端私钥失败: %w", err)
	}
	serverCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER})
	serverKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: serverKeyDER})

	files := map[string][]byte{caCertPath: caPEM, caKeyPath: caKeyPEM, certPath: serverCertPEM, keyPath: serverKeyPEM}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return tls.Certificate{}, nil, fmt.Errorf("写入 %s 失败: %w", path, err)
		}
	}
	cert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return cert, caPEM, nil
}

func mustSerial() *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return big.NewInt(time.Now().UnixNano())
	}
	return n
}

func urlHostname(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	// 避免引入 net/url 依赖歧义：手动取 host 部分。
	rest := raw
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	host := rest
	if h, _, err := net.SplitHostPort(rest); err == nil {
		host = h
	}
	return host, nil
}

// controllerMTLSCA 返回下发给 Agent 的控制器服务端 CA（未启用 mTLS 时为空）。
func controllerMTLSCA(cfg *config.Config) string {
	m := cfg.SDWAN.Controller.MTLS
	if !m.Enabled {
		return ""
	}
	if m.ServerCAFile != "" {
		if raw, err := os.ReadFile(m.ServerCAFile); err == nil {
			return string(raw)
		}
	}
	path := filepath.Join(cfg.SDWAN.DataDir, "controller-mtls", "ca.crt")
	if raw, err := os.ReadFile(path); err == nil {
		return string(raw)
	}
	return ""
}
