package bootstrap

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/repository"
)

func newMTLSTestRepo(t *testing.T) *repository.Repo {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "m.db")), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&entity.SDWANCA{}); err != nil {
		t.Fatal(err)
	}
	return &repository.Repo{DB: db}
}

func makeCA(t *testing.T, cn string) (*x509.Certificate, *ecdsa.PrivateKey, string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return cert, key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func makeClientCert(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey) tls.Certificate {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "node-1"},
		NotBefore:    time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// TestControllerMTLSMaterial 校验服务端证书可被下发的 CA 验证，客户端 CA 池只信任 mgmt CA。
func TestControllerMTLSMaterial(t *testing.T) {
	repo := newMTLSTestRepo(t)
	mgmtCA, mgmtKey, mgmtPEM := makeCA(t, "mgmt-ca")
	if err := repo.DB.Create(&entity.SDWANCA{
		Base:     entity.Base{ID: 1, CreateTime: time.Now()},
		TenantID: 1, NetworkID: 0, Kind: "ecdsa", CertPEM: mgmtPEM, Status: "active",
	}).Error; err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.SDWAN.DataDir = t.TempDir()
	cfg.SDWAN.PublicURL = "http://controller:8090"
	cfg.SDWAN.Controller.MTLS = config.MTLSConfig{
		Enabled: true, Listen: "0.0.0.0:8443",
		PublicURL: "https://controller:8443",
		Hosts:     []string{"controller", "10.77.0.10"},
	}

	m, err := buildControllerMTLS(nil, repo, cfg)
	if err != nil {
		t.Fatalf("构造 mTLS 材料失败: %v", err)
	}
	if len(m.caPEM) == 0 {
		t.Fatal("未生成下发给 Agent 的服务端 CA")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(m.caPEM) {
		t.Fatal("服务端 CA 非法")
	}
	leaf := m.config.Certificates[0]
	parsed, err := x509.ParseCertificate(leaf.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parsed.Verify(x509.VerifyOptions{Roots: pool, DNSName: "controller"}); err != nil {
		t.Fatalf("服务端证书校验失败: %v", err)
	}
	if len(parsed.IPAddresses) == 0 {
		t.Fatal("服务端证书缺少 IP SAN")
	}

	clientPool, err := m.clientCAPool()
	if err != nil {
		t.Fatalf("加载客户端 CA 池失败: %v", err)
	}
	good := makeClientCert(t, mgmtCA, mgmtKey)
	// 用 mgmt CA 校验客户端证书：应通过
	cert, err := x509.ParseCertificate(good.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: clientPool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("mgmt 客户端证书未被信任: %v", err)
	}
	// 另一套 CA 签发的客户端证书不应通过
	otherCA, otherKey, _ := makeCA(t, "other")
	bad := makeClientCert(t, otherCA, otherKey)
	badCert, _ := x509.ParseCertificate(bad.Certificate[0])
	if _, err := badCert.Verify(x509.VerifyOptions{Roots: clientPool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
		t.Fatal("非 mgmt CA 签发的客户端证书不应被信任")
	}
}
