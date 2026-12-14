package nebula

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// lookNebulaBinaries 探测 PATH 中是否有真实 nebula / nebula-cert。
//
// 冒烟测试只在本机安装了真实二进制时才有意义：缺失时明确 skip，避免 CI
// 或开发机因为未安装依赖而失败，也绝不伪造“已通过”。
func lookNebulaBinaries(t *testing.T) (nebulaBin, certBin string) {
	t.Helper()
	var err error
	nebulaBin, err = exec.LookPath("nebula")
	if err != nil {
		t.Skip("未安装 nebula 二进制，跳过真实二进制冒烟")
	}
	certBin, err = exec.LookPath("nebula-cert")
	if err != nil {
		t.Skip("未安装 nebula 二进制，跳过真实二进制冒烟")
	}
	t.Logf("使用真实二进制: nebula=%s nebula-cert=%s", nebulaBin, certBin)
	return nebulaBin, certBin
}

// runNebulaCmd 执行外部命令并断言退出码为 0；失败时输出完整命令与日志。
func runNebulaCmd(t *testing.T, timeout time.Duration, bin string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("%s %s 执行超时（%s）:\n%s", bin, strings.Join(args, " "), timeout, out)
	}
	if err != nil {
		t.Fatalf("%s %s 执行失败: %v\n%s", bin, strings.Join(args, " "), err, out)
	}
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 0 {
		t.Fatalf("%s %s 退出码非 0: %v\n%s", bin, strings.Join(args, " "), cmd.ProcessState, out)
	}
}

// TestRealNebulaConfigSmoke 用真实 nebula-cert 生成临时 PKI，走生产代码
// PrepareInstance 渲染配置，再用真实 `nebula -test` 校验。
//
// 覆盖链路：证书生成 → ConfigSpec 校验/渲染 → 实例落盘 → Nebula 真实解析。
// 全部产物位于 t.TempDir()，测试结束自动清理，不依赖外网。
func TestRealNebulaConfigSmoke(t *testing.T) {
	nebulaBin, certBin := lookNebulaBinaries(t)

	certDir := t.TempDir()
	caKey := filepath.Join(certDir, "ca.key")
	caCrt := filepath.Join(certDir, "ca.crt")
	hostKey := filepath.Join(certDir, "host.key")
	hostCrt := filepath.Join(certDir, "host.crt")

	// CA 限定 10.42.0.0/24，主机证书持有 10.42.0.2/24。
	runNebulaCmd(t, 30*time.Second, certBin, "ca",
		"-name", "sdwan-smoke-ca",
		"-networks", "10.42.0.0/24",
		"-out-key", caKey,
		"-out-crt", caCrt,
	)
	runNebulaCmd(t, 30*time.Second, certBin, "sign",
		"-ca-key", caKey,
		"-ca-crt", caCrt,
		"-name", "sdwan-smoke-host",
		"-networks", "10.42.0.2/24",
		"-out-key", hostKey,
		"-out-crt", hostCrt,
	)

	caPEM, err := os.ReadFile(caCrt)
	if err != nil {
		t.Fatalf("读取 CA 证书失败: %v", err)
	}
	certPEM, err := os.ReadFile(hostCrt)
	if err != nil {
		t.Fatalf("读取主机证书失败: %v", err)
	}
	keyPEM, err := os.ReadFile(hostKey)
	if err != nil {
		t.Fatalf("读取主机私钥失败: %v", err)
	}

	root := t.TempDir()
	spec := InstanceSpec{
		TenantID:  7,
		NodeID:    9,
		NetworkID: 42,
		Config: ConfigSpec{
			Lighthouse: Lighthouse{AmLighthouse: true},
			Listen:     Listen{Host: "0.0.0.0", Port: 4242},
			Tun: Tun{
				MTU:    1300,
				Routes: []TunRoute{{Route: "10.42.0.0/24", MTU: 1300}},
			},
			Firewall: &Firewall{
				InboundAction: "drop",
				Inbound: []FirewallRule{{
					Port: "any", Proto: "any", CIDR: "10.42.0.0/24",
				}},
			},
			Logging: Logging{Level: "info"},
		},
		CAPEM:    string(caPEM),
		CertPEM:  string(certPEM),
		KeyPEM:   string(keyPEM),
		Networks: []string{"10.42.0.0/24"},
	}

	// 走生产代码：校验 → 改写 PKI 绝对路径 → 渲染 → 落盘。
	if err := PrepareInstance(root, spec); err != nil {
		t.Fatalf("PrepareInstance: %v", err)
	}
	instDir := filepath.Join(root, "7", "9", "42")
	configPath := filepath.Join(instDir, "config.yaml")

	// 真实 Nebula 解析完整配置（-test 不创建 tun、不监听端口、不走网络）。
	runNebulaCmd(t, 60*time.Second, nebulaBin, "-test", "-config", configPath)

	// 再断言生成的配置能通过本项目自己的解析/校验函数。
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("读取实例配置失败: %v", err)
	}
	var decoded ConfigSpec
	if err := yaml.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("渲染产物无法反序列化: %v\n%s", err, raw)
	}
	nets, err := parseNetworks(spec.Networks)
	if err != nil {
		t.Fatalf("解析虚拟网段失败: %v", err)
	}
	if err := decoded.ValidateWith(nets); err != nil {
		t.Fatalf("渲染产物未通过 ValidateWith: %v\n%s", err, raw)
	}
	if decoded.PKI.CA != filepath.Join(instDir, "ca.crt") ||
		decoded.PKI.Cert != filepath.Join(instDir, "host.crt") ||
		decoded.PKI.Key != filepath.Join(instDir, "host.key") {
		t.Fatalf("PKI 路径未改写为实例目录绝对路径: %+v", decoded.PKI)
	}
	if decoded.Listen.Port != 4242 {
		t.Fatalf("listen.port = %d, want 4242", decoded.Listen.Port)
	}
	if decoded.Tun.Dev != TunDeviceName(42) {
		t.Fatalf("tun.dev = %q, want %q", decoded.Tun.Dev, TunDeviceName(42))
	}
}
