package config

import (
	"os"
	"path/filepath"
	"testing"
)

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取工作目录失败: %v", err)
	}
	return wd
}

// TestLoadCryptoAlgorithm 验证 sdwan.crypto_algorithm 的默认值与取值校验。
func TestLoadCryptoAlgorithm(t *testing.T) {
	write := func(body string) string {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("写配置文件失败: %v", err)
		}
		return path
	}
	base := `
app:
  port: 18080
mysql:
  driver: sqlite
  sqlite_path: ./data/test.db
jwt:
  secret: test-secret-0123456789abcdef
`
	cfg, err := Load(write(base))
	if err != nil {
		t.Fatalf("默认配置加载失败: %v", err)
	}
	if cfg.SDWAN.CryptoAlgorithm != "aes" {
		t.Fatalf("默认算法应为 aes，实际 %q", cfg.SDWAN.CryptoAlgorithm)
	}

	cfg, err = Load(write(base + "sdwan:\n  crypto_algorithm: SM4\n"))
	if err != nil {
		t.Fatalf("sm4 配置加载失败: %v", err)
	}
	if cfg.SDWAN.CryptoAlgorithm != "sm4" {
		t.Fatalf("算法应归一为 sm4，实际 %q", cfg.SDWAN.CryptoAlgorithm)
	}

	if _, err := Load(write(base + "sdwan:\n  crypto_algorithm: des\n")); err == nil {
		t.Fatal("非法算法应被拒绝")
	}
}
