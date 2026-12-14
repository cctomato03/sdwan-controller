package nebula

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	nconfig "github.com/slackhq/nebula/config"
)

func boolPtr(v bool) *bool { return &v }

func TestRenderDeterministic(t *testing.T) {
	spec := ConfigSpec{
		PKI: PKI{
			CA:   "/etc/sdwan/ca.crt",
			Cert: "/etc/sdwan/host.crt",
			Key:  "/etc/sdwan/host.key",
		},
		StaticHostMap: map[string][]string{
			"10.42.0.1": {"203.0.113.5:4242", "203.0.113.6:4242"},
			"10.42.0.2": {"198.51.100.7:4242"},
			"10.42.0.3": {"192.0.2.9:4242"},
		},
		Lighthouse: Lighthouse{AmLighthouse: true},
		Listen:     Listen{Host: "0.0.0.0", Port: 4242},
		Tun:        Tun{Dev: "sdw0", MTU: 1300},
		Logging:    Logging{Level: "info"},
	}

	first, err := spec.Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !bytes.HasPrefix(first, []byte("# Code generated")) {
		t.Fatalf("渲染产物缺少头部注释:\n%s", first)
	}
	for i := 0; i < 5; i++ {
		got, err := spec.Render()
		if err != nil {
			t.Fatalf("第 %d 次 Render: %v", i, err)
		}
		if !bytes.Equal(first, got) {
			t.Fatalf("第 %d 次渲染结果不确定:\n--- first ---\n%s\n--- got ---\n%s", i, first, got)
		}
	}
}

func TestRenderParseableByNebula(t *testing.T) {
	spec := ConfigSpec{
		PKI: PKI{
			CA:   "/etc/sdwan/ca.crt",
			Cert: "/etc/sdwan/host.crt",
			Key:  "/etc/sdwan/host.key",
		},
		StaticHostMap: map[string][]string{
			"10.42.0.1": {"203.0.113.5:4242"},
		},
		Lighthouse: Lighthouse{
			Hosts:    []string{"10.42.0.1"},
			Interval: 15,
		},
		Listen:         Listen{Host: "0.0.0.0", Port: 4242, Batch: 64},
		Punchy:         &Punchy{Punch: true, Respond: true},
		Cipher:         "aes",
		PreferredRange: []string{"10.42.0.0/16"},
		Tun: Tun{
			Dev: "sdw0",
			MTU: 1300,
			Routes: []TunRoute{
				{Route: "10.42.0.0/24", MTU: 1300},
			},
			UnsafeRoutes: []UnsafeRoute{
				{Route: "192.168.0.0/24", Via: []Gateway{{Gateway: "10.42.0.1"}}},
			},
		},
		Firewall: &Firewall{
			InboundAction: "drop",
			Inbound: []FirewallRule{
				{Port: "any", Proto: "any", CIDR: "10.42.0.0/24"},
			},
		},
		Logging: Logging{Level: "info", Format: "text"},
	}

	rendered, err := spec.Render()
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	c := nconfig.NewC(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := c.LoadString(string(rendered)); err != nil {
		t.Fatalf("Nebula 无法解析渲染产物: %v\n%s", err, rendered)
	}

	if got := c.GetString("pki.ca", ""); got != spec.PKI.CA {
		t.Fatalf("pki.ca = %q, want %q", got, spec.PKI.CA)
	}
	if got := c.GetString("pki.cert", ""); got != spec.PKI.Cert {
		t.Fatalf("pki.cert = %q, want %q", got, spec.PKI.Cert)
	}
	if got := c.GetString("pki.key", ""); got != spec.PKI.Key {
		t.Fatalf("pki.key = %q, want %q", got, spec.PKI.Key)
	}
	if got := c.GetInt("listen.port", 0); got != 4242 {
		t.Fatalf("listen.port = %d, want 4242", got)
	}
	hosts := c.GetStringSlice("lighthouse.hosts", nil)
	if len(hosts) != 1 || hosts[0] != "10.42.0.1" {
		t.Fatalf("lighthouse.hosts = %v, want [10.42.0.1]", hosts)
	}
	if got := c.GetString("firewall.inbound_action", ""); got != "drop" {
		t.Fatalf("firewall.inbound_action = %q, want drop", got)
	}
	routes, ok := c.Get("tun.unsafe_routes").([]any)
	if !ok || len(routes) != 1 {
		t.Fatalf("tun.unsafe_routes = %#v, want 1 条记录", c.Get("tun.unsafe_routes"))
	}
}

func baseConfig() ConfigSpec {
	return ConfigSpec{
		Lighthouse: Lighthouse{AmLighthouse: true},
		Listen:     Listen{Host: "0.0.0.0", Port: 4242},
		Tun:        Tun{Dev: "sdw0", MTU: 1300},
		Logging:    Logging{Level: "info"},
	}
}

func TestValidate(t *testing.T) {
	networks := []netip.Prefix{netip.MustParsePrefix("10.42.0.0/24")}

	cases := []struct {
		name     string
		mutate   func(*ConfigSpec)
		withPKI  bool
		networks []netip.Prefix
		wantErr  bool
	}{
		{
			name: "合法配置",
		},
		{
			name:    "tun.dev 含空格",
			mutate:  func(c *ConfigSpec) { c.Tun.Dev = "bad dev" },
			wantErr: true,
		},
		{
			name:    "tun.dev 超长",
			mutate:  func(c *ConfigSpec) { c.Tun.Dev = strings.Repeat("a", 16) },
			wantErr: true,
		},
		{
			name:    "非灯塔缺少 lighthouse.hosts",
			mutate:  func(c *ConfigSpec) { c.Lighthouse = Lighthouse{} },
			wantErr: true,
		},
		{
			name:    "tun.mtu 过小",
			mutate:  func(c *ConfigSpec) { c.Tun.MTU = 400 },
			wantErr: true,
		},
		{
			name: "防火墙端口非法",
			mutate: func(c *ConfigSpec) {
				c.Firewall = &Firewall{Inbound: []FirewallRule{{Port: "abc", CIDR: "10.0.0.0/8"}}}
			},
			wantErr: true,
		},
		{
			name: "防火墙协议非法",
			mutate: func(c *ConfigSpec) {
				c.Firewall = &Firewall{Inbound: []FirewallRule{{Port: "any", Proto: "gre", CIDR: "10.0.0.0/8"}}}
			},
			wantErr: true,
		},
		{
			name: "防火墙默认动作非法",
			mutate: func(c *ConfigSpec) {
				c.Firewall = &Firewall{InboundAction: "allow"}
			},
			wantErr: true,
		},
		{
			name: "relay 角色冲突",
			mutate: func(c *ConfigSpec) {
				c.Relay = &Relay{AmRelay: true, Relays: []string{"10.42.0.1"}}
			},
			wantErr: true,
		},
		{
			name: "路由落在网段外",
			mutate: func(c *ConfigSpec) {
				c.Tun.Routes = []TunRoute{{Route: "192.168.5.0/24", MTU: 1280}}
			},
			withPKI:  true,
			networks: networks,
			wantErr:  true,
		},
		{
			name: "路由落在网段内",
			mutate: func(c *ConfigSpec) {
				c.Tun.Routes = []TunRoute{{Route: "10.42.0.0/25", MTU: 1280}}
			},
			withPKI:  true,
			networks: networks,
		},
		{
			name: "unsafe 路由落在网段内",
			mutate: func(c *ConfigSpec) {
				c.Tun.UnsafeRoutes = []UnsafeRoute{{
					Route: "10.42.0.128/25",
					Via:   []Gateway{{Gateway: "10.42.0.1"}},
				}}
			},
			withPKI:  true,
			networks: networks,
			wantErr:  true,
		},
		{
			name: "unsafe 路由落在网段外",
			mutate: func(c *ConfigSpec) {
				c.Tun.UnsafeRoutes = []UnsafeRoute{{
					Route: "192.168.9.0/24",
					Via:   []Gateway{{Gateway: "10.42.0.1"}},
				}}
			},
			withPKI:  true,
			networks: networks,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := baseConfig()
			if tc.withPKI {
				spec.PKI = PKI{CA: "ca.crt", Cert: "host.crt", Key: "host.key"}
			}
			if tc.mutate != nil {
				tc.mutate(&spec)
			}

			var err error
			if tc.withPKI {
				err = spec.ValidateWith(tc.networks)
			} else {
				err = spec.Validate()
			}

			if tc.wantErr && err == nil {
				t.Fatalf("期望校验失败，实际通过")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("期望校验通过，实际失败: %v", err)
			}
		})
	}
}

func TestTunDeviceName(t *testing.T) {
	a := TunDeviceName(1001)
	if len(a) != 11 {
		t.Fatalf("设备名长度 = %d（%q），期望 11", len(a), a)
	}
	if !strings.HasPrefix(a, "sdw") {
		t.Fatalf("设备名 %q 未以 sdw 开头", a)
	}
	if again := TunDeviceName(1001); again != a {
		t.Fatalf("同一网络得到不同设备名: %q vs %q", a, again)
	}
	if b := TunDeviceName(1002); b == a {
		t.Fatalf("不同网络得到相同设备名 %q", a)
	}
}

func testSpec(tenantID, networkID uint64) InstanceSpec {
	return InstanceSpec{
		TenantID:    tenantID,
		NodeID:      1,
		NetworkID:   networkID,
		NetworkCode: fmt.Sprintf("net-%d", networkID),
		Config: ConfigSpec{
			Lighthouse: Lighthouse{AmLighthouse: true},
			Listen:     Listen{Host: "0.0.0.0", Port: 0},
			Tun:        Tun{MTU: 1300},
			Logging:    Logging{Level: "info"},
		},
		CAPEM:    "ca-pem",
		CertPEM:  "cert-pem",
		KeyPEM:   "key-pem",
		Networks: []string{"10.42.0.0/24"},
	}
}

func TestPrepare(t *testing.T) {
	root := t.TempDir()

	spec := testSpec(11, 21)
	first, err := spec.prepare(root)
	if err != nil {
		t.Fatalf("首次 prepare: %v", err)
	}
	if !first.changed {
		t.Fatal("首次 prepare 未写入文件")
	}

	assertPerm(t, first.dir, 0o700)
	assertPerm(t, first.dir+"/ca.crt", 0o644)
	assertPerm(t, first.dir+"/host.crt", 0o644)
	assertPerm(t, first.dir+"/host.key", 0o600)
	assertPerm(t, first.configPath, 0o644)

	second, err := spec.prepare(root)
	if err != nil {
		t.Fatalf("第二次 prepare: %v", err)
	}
	if second.changed {
		t.Fatal("内容未变时仍重写了文件")
	}
	if second.fingerprint != first.fingerprint {
		t.Fatalf("指纹不稳定: %s vs %s", first.fingerprint, second.fingerprint)
	}

	changed := testSpec(11, 21)
	changed.Config.Logging.Level = "debug"
	third, err := changed.prepare(root)
	if err != nil {
		t.Fatalf("变更后 prepare: %v", err)
	}
	if !third.changed {
		t.Fatal("配置变化后未重写文件")
	}
	if third.fingerprint == first.fingerprint {
		t.Fatal("配置变化后指纹未改变")
	}
}

func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	// Windows 无 POSIX 权限语义，Stat 报告的权限位与 Unix 不同，跳过断言
	if os.PathSeparator == '\\' {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s 权限 = %o, want %o", path, got, want)
	}
}

// --- 进程管理器测试替身 ---

type fakeProc struct {
	key    string
	pid    int
	exited chan struct{}
	once   sync.Once
}

func (p *fakeProc) PID() int { return p.pid }

func (p *fakeProc) Wait() error {
	<-p.exited
	return nil
}

// Signal 模拟 Nebula 收到信号后退出。
func (p *fakeProc) Signal(os.Signal) error {
	p.stop()
	return nil
}

func (p *fakeProc) stop() {
	p.once.Do(func() { close(p.exited) })
}

type fakeRunner struct {
	mu      sync.Mutex
	nextPID int
	procs   map[string][]*fakeProc
	fail    map[string]bool
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		procs: make(map[string][]*fakeProc),
		fail:  make(map[string]bool),
	}
}

func (r *fakeRunner) Start(_ context.Context, spec ProcSpec) (Handle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail[spec.Key] {
		return nil, fmt.Errorf("模拟启动失败: %s", spec.Key)
	}
	r.nextPID++
	p := &fakeProc{key: spec.Key, pid: r.nextPID, exited: make(chan struct{})}
	r.procs[spec.Key] = append(r.procs[spec.Key], p)
	return p, nil
}

func (r *fakeRunner) count(key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.procs[key])
}

func (r *fakeRunner) latest(key string) *fakeProc {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.procs[key]
	if len(list) == 0 {
		return nil
	}
	return list[len(list)-1]
}

func (r *fakeRunner) setFail(key string) {
	r.mu.Lock()
	r.fail[key] = true
	r.mu.Unlock()
}

func (r *fakeRunner) clearFail(key string) {
	r.mu.Lock()
	delete(r.fail, key)
	r.mu.Unlock()
}

func testPolicy() RestartPolicy {
	return RestartPolicy{
		MaxAttempts: 3,
		BaseDelay:   time.Millisecond,
		MaxDelay:    5 * time.Millisecond,
		StableAfter: 50 * time.Millisecond,
		StopGrace:   20 * time.Millisecond,
	}
}

func waitFor(t *testing.T, timeout time.Duration, msg string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", msg)
}

func TestManagerReconcile(t *testing.T) {
	// Windows 无 POSIX 信号/进程组语义，fake PID 与真实进程共存导致 processAlive 误判，跳过
	if isWindowsOS() {
		t.Skip("Windows 无 POSIX 进程语义，跳过进程管理器测试")
	}
	root := t.TempDir()
	runner := newFakeRunner()
	m := NewManager("/usr/bin/nebula", root, WithRunner(runner), WithRestartPolicy(testPolicy()))
	defer m.Close()

	ctx := context.Background()
	a := testSpec(1, 11)
	b := testSpec(1, 12)
	keyA, keyB := a.Key(), b.Key()

	res, err := m.Apply(ctx, []InstanceSpec{a, b})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Errors != nil || res.Started != 2 {
		t.Fatalf("首次 Apply = %+v, want Started=2", res)
	}
	waitFor(t, 5*time.Second, "两个实例进入 running", func() bool {
		sa, okA := m.State(keyA)
		sb, okB := m.State(keyB)
		return okA && okB && sa.State == StateRunning && sb.State == StateRunning && sa.PID != 0 && sb.PID != 0
	})
	pidA := mustState(t, m, keyA).PID
	pidB := mustState(t, m, keyB).PID

	// 幂等：同样的配置不应重启进程。
	res, err = m.Apply(ctx, []InstanceSpec{a, b})
	if err != nil {
		t.Fatalf("幂等 Apply: %v", err)
	}
	if res.Unchanged != 2 || res.Started != 0 || res.Restarted != 0 || res.Stopped != 0 {
		t.Fatalf("幂等 Apply = %+v, want Unchanged=2", res)
	}
	if got := mustState(t, m, keyA).PID; got != pidA {
		t.Fatalf("未变化的实例被重启: pid %d -> %d", pidA, got)
	}
	if got := mustState(t, m, keyB).PID; got != pidB {
		t.Fatalf("未变化的实例被重启: pid %d -> %d", pidB, got)
	}
	if runner.count(keyA) != 1 || runner.count(keyB) != 1 {
		t.Fatalf("进程数异常: a=%d b=%d", runner.count(keyA), runner.count(keyB))
	}

	// 只改 A 的配置：A 应重启，B 不受影响。
	a2 := a
	a2.Config.Logging.Level = "debug"
	res, err = m.Apply(ctx, []InstanceSpec{a2, b})
	if err != nil {
		t.Fatalf("变更 Apply: %v", err)
	}
	if res.Restarted != 1 || res.Unchanged != 1 {
		t.Fatalf("变更 Apply = %+v, want Restarted=1 Unchanged=1", res)
	}
	waitFor(t, 5*time.Second, "A 重启后进入 running", func() bool {
		s, ok := m.State(keyA)
		return ok && s.State == StateRunning && s.PID != 0 && s.PID != pidA
	})
	if got := runner.count(keyA); got != 2 {
		t.Fatalf("A 启动次数 = %d, want 2", got)
	}
	if got := runner.count(keyB); got != 1 {
		t.Fatalf("B 被误重启: 启动次数 = %d, want 1", got)
	}

	// 模拟 B 崩溃：应自动拉起新进程（故障隔离）。
	runner.latest(keyB).stop()
	waitFor(t, 5*time.Second, "B 崩溃后自动重启", func() bool {
		s, ok := m.State(keyB)
		return ok && s.State == StateRunning && runner.count(keyB) >= 2 && s.PID != pidB
	})

	// 从期望集合中移除 B：B 应被停止。
	res, err = m.Apply(ctx, []InstanceSpec{a2})
	if err != nil {
		t.Fatalf("移除 Apply: %v", err)
	}
	if res.Stopped != 1 {
		t.Fatalf("移除 Apply = %+v, want Stopped=1", res)
	}
	if _, ok := m.State(keyB); ok {
		t.Fatal("B 已被移除，但状态仍存在")
	}

	if err := m.Stop(keyA); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, ok := m.State(keyA); ok {
		t.Fatal("Stop 后实例状态仍存在")
	}
	if err := m.Stop(keyA); err != nil {
		t.Fatalf("重复 Stop 应幂等: %v", err)
	}
}

func mustState(t *testing.T, m *Manager, key string) InstanceState {
	t.Helper()
	s, ok := m.State(key)
	if !ok {
		t.Fatalf("实例 %s 不存在", key)
	}
	return s
}

func TestManagerRestartCeiling(t *testing.T) {
	root := t.TempDir()
	runner := newFakeRunner()
	a := testSpec(2, 31)
	runner.setFail(a.Key())

	policy := testPolicy()
	policy.MaxAttempts = 2
	m := NewManager("/usr/bin/nebula", root, WithRunner(runner), WithRestartPolicy(policy))
	defer m.Close()

	if _, err := m.Apply(context.Background(), []InstanceSpec{a}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	waitFor(t, 5*time.Second, "连续失败后进入 failed", func() bool {
		s, ok := m.State(a.Key())
		return ok && s.State == StateFailed
	})
	if s := mustState2(t, m, a.Key()); !strings.Contains(s.LastErr, "模拟启动失败") {
		t.Fatalf("LastErr = %q, want 包含启动失败原因", s.LastErr)
	}
}

func mustState2(t *testing.T, m *Manager, key string) InstanceState {
	t.Helper()
	s, ok := m.State(key)
	if !ok {
		t.Fatalf("实例 %s 不存在", key)
	}
	return s
}

func TestManagerApplyRejectsInvalidSpec(t *testing.T) {
	root := t.TempDir()
	runner := newFakeRunner()
	m := NewManager("/usr/bin/nebula", root, WithRunner(runner), WithRestartPolicy(testPolicy()))
	defer m.Close()

	ctx := context.Background()
	a := testSpec(3, 41)
	if _, err := m.Apply(ctx, []InstanceSpec{a}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	waitFor(t, 5*time.Second, "A 进入 running", func() bool {
		s, ok := m.State(a.Key())
		return ok && s.State == StateRunning
	})

	// 一份非法的 A（缺私钥）不应拆掉正在运行的 A；合法的 B 仍应启动。
	badA := a
	badA.CertPEM = ""
	b := testSpec(3, 42)

	res, err := m.Apply(ctx, []InstanceSpec{badA, b})
	if err != nil {
		t.Fatalf("混合 Apply: %v", err)
	}
	if len(res.Errors) == 0 {
		t.Fatal("非法配置未产生错误")
	}
	if res.Started != 1 || res.Stopped != 0 || res.Restarted != 0 {
		t.Fatalf("混合 Apply = %+v, want Started=1 Stopped=0", res)
	}
	if s := mustState(t, m, a.Key()); s.State != StateRunning {
		t.Fatalf("非法配置把正在运行的 A 停掉了: %+v", s)
	}
	if runner.count(a.Key()) != 1 {
		t.Fatalf("A 进程数 = %d, want 1", runner.count(a.Key()))
	}
	waitFor(t, 5*time.Second, "B 进入 running", func() bool {
		s, ok := m.State(b.Key())
		return ok && s.State == StateRunning
	})

	// 全部非法时不应停止任何实例。
	res, err = m.Apply(ctx, []InstanceSpec{badA})
	if err != nil {
		t.Fatalf("全非法 Apply: %v", err)
	}
	if len(res.Errors) == 0 {
		t.Fatal("全非法 Apply 未产生错误")
	}
	if res.Started != 0 || res.Stopped != 0 {
		t.Fatalf("全非法 Apply = %+v, want 无变更", res)
	}
	if _, ok := m.State(a.Key()); !ok {
		t.Fatal("全非法 Apply 把 A 移除了")
	}
}

// failed 实例在配置未变时再次 Apply，必须重建运行循环并回到 running。
func TestManagerApplyRebuildsFailed(t *testing.T) {
	root := t.TempDir()
	runner := newFakeRunner()
	a := testSpec(4, 51)
	runner.setFail(a.Key())

	policy := testPolicy()
	policy.MaxAttempts = 2
	m := NewManager("/usr/bin/nebula", root, WithRunner(runner), WithRestartPolicy(policy))
	defer m.Close()

	ctx := context.Background()
	if _, err := m.Apply(ctx, []InstanceSpec{a}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	waitFor(t, 5*time.Second, "连续失败后进入 failed", func() bool {
		s, ok := m.State(a.Key())
		return ok && s.State == StateFailed
	})

	runner.clearFail(a.Key())
	res, err := m.Apply(ctx, []InstanceSpec{a})
	if err != nil {
		t.Fatalf("重建 Apply: %v", err)
	}
	if res.Restarted != 1 || res.Unchanged != 0 {
		t.Fatalf("重建 Apply = %+v, want Restarted=1 Unchanged=0", res)
	}
	waitFor(t, 5*time.Second, "failed 实例重建后进入 running", func() bool {
		s, ok := m.State(a.Key())
		return ok && s.State == StateRunning && s.PID != 0
	})
	if got := runner.count(a.Key()); got != 1 {
		t.Fatalf("重建后成功启动次数 = %d, want 1", got)
	}
}

// 同一实例被并发 Apply 时，串行化保证只拉起一个进程。
func TestManagerConcurrentApplyStartsOnce(t *testing.T) {
	// Windows 无 POSIX 进程语义，同 TestManagerReconcile 跳过
	if isWindowsOS() {
		t.Skip("Windows 无 POSIX 进程语义，跳过进程管理器测试")
	}
	root := t.TempDir()
	runner := newFakeRunner()
	m := NewManager("/usr/bin/nebula", root, WithRunner(runner), WithRestartPolicy(testPolicy()))
	defer m.Close()

	a := testSpec(5, 61)
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.Apply(context.Background(), []InstanceSpec{a})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("并发 Apply: %v", err)
		}
	}

	waitFor(t, 5*time.Second, "实例进入 running", func() bool {
		s, ok := m.State(a.Key())
		return ok && s.State == StateRunning
	})
	if got := runner.count(a.Key()); got != 1 {
		t.Fatalf("并发 Apply 启动了 %d 个进程, want 1", got)
	}
}

// 启动成功后写入状态文件，正常停止时删除。
func TestProcStateFileLifecycle(t *testing.T) {
	root := t.TempDir()
	runner := newFakeRunner()
	m := NewManager("/usr/bin/nebula", root, WithRunner(runner), WithRestartPolicy(testPolicy()))
	defer m.Close()

	a := testSpec(6, 71)
	if _, err := m.Apply(context.Background(), []InstanceSpec{a}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	waitFor(t, 5*time.Second, "实例进入 running", func() bool {
		s, ok := m.State(a.Key())
		return ok && s.State == StateRunning
	})

	dir := filepath.Join(root, "6", "1", "71")
	statePath := filepath.Join(dir, procStateFileName)
	var st procStateFile
	waitFor(t, 5*time.Second, "启动后写入状态文件", func() bool {
		var ok bool
		st, ok = readProcState(dir)
		return ok
	})
	if want := mustState(t, m, a.Key()).PID; st.PID != want {
		t.Fatalf("状态文件 pid = %d, want %d", st.PID, want)
	}
	if st.Fingerprint == "" {
		t.Fatal("状态文件缺少配置指纹")
	}
	if st.Group {
		t.Fatal("fake Handle 不应被标记为独立进程组")
	}

	if err := m.Stop(a.Key()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("正常停止后状态文件仍存在: %v", err)
	}
}
