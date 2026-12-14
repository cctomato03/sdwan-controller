package nebula

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// InstanceSpec 描述节点上一个虚拟网络对应的 Nebula 实例。
//
// 每个实例拥有独立的目录、tun 设备、CA/证书/私钥与配置文件，互不共享
// （指标 13/14/15）。同一份 Input 渲染出的配置文件逐字节一致，因此可以用
// 指纹判断“配置是否变化”，避免无意义的进程重启。
type InstanceSpec struct {
	TenantID    uint64
	NodeID      uint64
	NetworkID   uint64
	NetworkCode string

	// Dir 为实例目录；为空时按 root/tenant/node/network 生成。
	Dir string
	// TunDev 为该实例独占的 tun 设备名；为空时由 TunDeviceName 生成。
	TunDev string

	// Config 为实例的 Nebula 配置。PKI 路径会被 prepare 覆盖为实例目录内的绝对路径。
	Config ConfigSpec

	// CAPEM / CertPEM / KeyPEM 为该实例独立的 CA、主机证书与私钥。
	CAPEM   string
	CertPEM string
	KeyPEM  string

	// Networks 为本实例的虚拟网段，用于校验 tun.routes / tun.unsafe_routes。
	// 为空表示跳过包含关系校验。
	Networks []string
}

// Key 是实例在管理器内的唯一键：租户/节点/网络。
func (s InstanceSpec) Key() string {
	return fmt.Sprintf("%d/%d/%d", s.TenantID, s.NodeID, s.NetworkID)
}

// TunDeviceName 由网络 ID 派生稳定且短的 tun 设备名。
//
// Linux 接口名上限 15 字节；"sdw" + 8 位十六进制 = 11 字节，留足余量，
// 且同一网络在所有节点上得到相同设备名，便于排障与路由规划。
func TunDeviceName(networkID uint64) string {
	sum := sha256.Sum256([]byte(strconv.FormatUint(networkID, 10)))
	return "sdw" + hex.EncodeToString(sum[:4])
}

// preparedInstance 是落盘完成、可以直接交给进程管理器的实例。
type preparedInstance struct {
	key         string
	tenantID    uint64
	nodeID      uint64
	networkID   uint64
	networkCode string
	tunDev      string
	dir         string
	configPath  string
	fingerprint string
	changed     bool

	// orig 是调用方传入的原始 InstanceSpec，供 Ensure 在增量合并时复用：
	// 未被本次下发的实例按原样重新提交，避免丢失调用方语义。
	orig InstanceSpec
}

// normalize 补齐默认值。不修改原始 InstanceSpec 的调用方语义：调用方传入
// 空 Dir/TunDev 时，这里派生；已显式指定则保持。
func (s *InstanceSpec) normalize(root string) {
	s.Dir = strings.TrimSpace(s.Dir)
	if s.Dir == "" {
		s.Dir = filepath.Join(root,
			strconv.FormatUint(s.TenantID, 10),
			strconv.FormatUint(s.NodeID, 10),
			strconv.FormatUint(s.NetworkID, 10))
	}
	if strings.TrimSpace(s.TunDev) == "" {
		s.TunDev = TunDeviceName(s.NetworkID)
	}
	if strings.TrimSpace(s.Config.Tun.Dev) == "" {
		s.Config.Tun.Dev = s.TunDev
	}
}

// PrepareInstance 仅校验并落盘实例配置，不启动/管理进程。
//
// 供 ManageNebula=false 的节点使用：Agent 仍需把控制面下发的证书与配置
// 持久化到磁盘（便于外部进程管理器或人工运维接管），但不负责拉起 Nebula。
// 落盘语义与 Manager.Apply 完全一致（目录 0700、私钥 0600、原子写入）。
func PrepareInstance(root string, spec InstanceSpec) error {
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("nebula 实例根目录不能为空")
	}
	_, err := spec.prepare(root)
	return err
}

// prepare 校验并落盘实例配置。
//
// 步骤：
//  1. 补齐默认值并校验租户/网络/证书；
//  2. 把 PKI 路径改写为实例目录内的绝对路径（Nebula 不会以配置文件所在
//     目录为基准解析相对路径）；
//  3. 校验隧道路由与虚拟网段的包含关系；
//  4. 渲染配置并计算指纹（配置 + 三份 PEM，用 NUL 分隔）；
//  5. 逐文件比较内容后原子替换，只有内容/权限变化时才写入。
//
// changed 表示本次是否真正改写了磁盘文件。
func (s InstanceSpec) prepare(root string) (*preparedInstance, error) {
	spec := s
	spec.normalize(root)
	if spec.TenantID == 0 {
		return nil, fmt.Errorf("nebula 实例缺少 tenant_id")
	}
	if spec.NetworkID == 0 {
		return nil, fmt.Errorf("nebula 实例缺少 network_id（租户 %d）", spec.TenantID)
	}
	switch {
	case strings.TrimSpace(spec.CAPEM) == "":
		return nil, fmt.Errorf("实例 %s 缺少 CA 证书", spec.Key())
	case strings.TrimSpace(spec.CertPEM) == "":
		return nil, fmt.Errorf("实例 %s 缺少主机证书", spec.Key())
	case strings.TrimSpace(spec.KeyPEM) == "":
		return nil, fmt.Errorf("实例 %s 缺少主机私钥", spec.Key())
	}

	dir, err := filepath.Abs(spec.Dir)
	if err != nil {
		return nil, fmt.Errorf("解析实例目录 %s: %w", spec.Dir, err)
	}
	spec.Dir = dir

	caPath := filepath.Join(dir, "ca.crt")
	certPath := filepath.Join(dir, "host.crt")
	keyPath := filepath.Join(dir, "host.key")
	spec.Config.PKI.CA = caPath
	spec.Config.PKI.Cert = certPath
	spec.Config.PKI.Key = keyPath

	networks, err := parseNetworks(spec.Networks)
	if err != nil {
		return nil, fmt.Errorf("实例 %s: %w", spec.Key(), err)
	}
	if err := spec.Config.ValidateWith(networks); err != nil {
		return nil, fmt.Errorf("实例 %s 配置非法: %w", spec.Key(), err)
	}
	rendered, err := spec.Config.Render()
	if err != nil {
		return nil, fmt.Errorf("实例 %s: %w", spec.Key(), err)
	}

	h := sha256.New()
	h.Write(rendered)
	h.Write([]byte{0})
	h.Write([]byte(spec.CAPEM))
	h.Write([]byte{0})
	h.Write([]byte(spec.CertPEM))
	h.Write([]byte{0})
	h.Write([]byte(spec.KeyPEM))

	p := &preparedInstance{
		key:         spec.Key(),
		tenantID:    spec.TenantID,
		nodeID:      spec.NodeID,
		networkID:   spec.NetworkID,
		networkCode: spec.NetworkCode,
		tunDev:      spec.TunDev,
		dir:         dir,
		configPath:  filepath.Join(dir, "config.yaml"),
		fingerprint: hex.EncodeToString(h.Sum(nil)),
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建实例目录 %s: %w", dir, err)
	}
	// 显式收紧权限：实例目录内有独立私钥，任何用户都不应可读。
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("设置实例目录权限 %s: %w", dir, err)
	}

	files := []struct {
		path string
		data []byte
		perm fs.FileMode
	}{
		{caPath, []byte(spec.CAPEM), 0o644},
		{certPath, []byte(spec.CertPEM), 0o644},
		{keyPath, []byte(spec.KeyPEM), 0o600},
		{p.configPath, rendered, 0o644},
	}
	for _, f := range files {
		changed, err := writeFileIfChanged(f.path, f.data, f.perm)
		if err != nil {
			return nil, fmt.Errorf("实例 %s 写入 %s: %w", p.key, filepath.Base(f.path), err)
		}
		if changed {
			p.changed = true
		}
	}
	return p, nil
}

// parseNetworks 解析虚拟网段列表。空列表返回 nil，表示跳过包含关系校验。
func parseNetworks(list []string) ([]netip.Prefix, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(list))
	for _, raw := range list {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("虚拟网段非法 %q: %w", item, err)
		}
		out = append(out, p.Masked())
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// isWindowsOS 报告当前是否运行在 Windows（无 POSIX 权限语义）。
func isWindowsOS() bool { return os.PathSeparator == '\\' }

// writeFileIfChanged 仅在内容或权限变化时原子替换文件。
//
// 写入流程：同目录临时文件 → fchmod → write → fsync → rename，保证
// Nebula 读到的配置文件要么是旧版本要么是新版本，不会读到半截文件。
func writeFileIfChanged(path string, data []byte, perm fs.FileMode) (bool, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if info.Size() == int64(len(data)) {
			// Windows 无 POSIX 权限语义，Stat 报告的权限位与写入值不同，跳过权限比对
			if isWindowsOS() || info.Mode().Perm() == perm {
				if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
					return false, nil
				}
			}
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, fmt.Errorf("创建目录 %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp")
	if err != nil {
		return false, fmt.Errorf("创建临时文件: %w", err)
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		return false, fmt.Errorf("设置权限: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return false, fmt.Errorf("写入: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return false, fmt.Errorf("落盘: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("关闭临时文件: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return false, fmt.Errorf("替换目标文件: %w", err)
	}
	cleanup = false
	return true, nil
}
