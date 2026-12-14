package service

import (
	"context"
	"slices"
	"testing"

	"github.com/slackhq/nebula/cert"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/nebula"
)

// TestSDWANCertNetworks 覆盖数据面证书 networks 的生成规则：
// 节点 VIP /32 在前，其后是“VIP/网络掩码位长”（保留 VIP 主机地址）。
//
// 网络网段必须以主机形式声明：Nebula 会把证书中每个网络的 Addr() 按 /32
// 插入 myVpnAddrsTable，若各节点都写网络地址（如 10.88.0.0/16），握手时
// 会互相命中自身表而被判定“与自己握手”并拒绝建链。
//
// 子网 CIDR 只做合法性与归属校验，不再写入证书；最小授权由 tun.routes
// 承载（掩码范围仍覆盖全部网内子网）。
func TestSDWANCertNetworks(t *testing.T) {
	tests := []struct {
		name    string
		vip     string
		netCIDR string
		subnets []string
		want    []string
		wantErr bool
	}{
		{
			name:    "网络网段 + 子网",
			vip:     "10.88.0.11",
			netCIDR: "10.88.0.0/16",
			subnets: []string{"10.88.3.0/24", "10.88.2.0/24"},
			// 子网只做校验不进证书（否则多节点 Addr() 碰撞触发自拒），
			// 网络网段以 VIP/掩码位长 声明。
			want: []string{"10.88.0.11/32", "10.88.0.11/16"},
		},
		{
			name:    "子网超出网络网段直接报错",
			vip:     "10.88.0.11",
			netCIDR: "10.88.0.0/16",
			subnets: []string{"10.99.0.0/24"},
			wantErr: true,
		},
		{
			name:    "子网 CIDR 非法直接报错",
			vip:     "10.88.0.11",
			netCIDR: "10.88.0.0/16",
			subnets: []string{"10.88.2.0/33"},
			wantErr: true,
		},
		{
			name:    "网络网段 CIDR 非法直接报错",
			vip:     "10.88.0.11",
			netCIDR: "not-a-cidr",
			wantErr: true,
		},
		{
			name:    "非掩码子网按掩码归并",
			vip:     "10.88.0.11/32",
			netCIDR: "10.88.0.0/16",
			subnets: []string{"10.88.4.9/24", "10.88.0.0/16"},
			want:    []string{"10.88.0.11/32", "10.88.0.11/16"},
		},
		{
			name:    "网络网段即 /32 时只保留一条",
			vip:     "10.88.0.11",
			netCIDR: "10.88.0.11/32",
			want:    []string{"10.88.0.11/32"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sdwanCertNetworks(tt.vip, tt.netCIDR, tt.subnets)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际得到 %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("意外报错: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("结果 %v，期望 %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("结果 %v，期望 %v", got, tt.want)
				}
			}
		})
	}
}

// TestSDWANApproveIssuesCertCoveringRoutes 端到端锁定上线故障：
// 审批签发出的数据面证书必须覆盖编译出的全部 tun.routes，
// 且不得向节点下发其它节点独占绑定的子网。
func TestSDWANApproveIssuesCertCoveringRoutes(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	net := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("cert-net", "cert-net", "10.90.0.0/16"))
	netReq := simpleSDWANNetworkReq("cert-net", "cert-net", "10.90.0.0/16")
	netReq.Lighthouse = true
	if upd, err := svc.UpdateSDWANNetwork(ctx, net.ID, netReq, p); err != nil {
		t.Fatalf("启用灯塔失败: %v", err)
	} else {
		net = upd
	}
	own := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("own", "10.90.1.0/24"))
	shared := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("shared", "10.90.2.0/24"))
	otherNode := mustCreateSDWANNode(t, svc, p, "SN-CERT-OTHER")
	otherSub := mustCreateSDWANSubnet(t, svc, p, net.ID, simpleSDWANSubnetReq("other", "10.90.3.0/24"))
	mustBindSDWANNode(t, db, p.TenantID, otherNode.ID, net.ID, "10.90.3.1", "joining")
	if err := db.Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND node_id = ? AND network_id = ?", p.TenantID, otherNode.ID, net.ID).
		Update("subnet_id", otherSub.ID).Error; err != nil {
		t.Fatalf("绑定其它节点子网失败: %v", err)
	}
	for _, sub := range []*entity.SDWANSubnet{own, shared} {
		if err := db.Model(&entity.SDWANSubnet{}).Where("id = ?", sub.ID).
			Updates(map[string]any{"published": true, "status": 1}).Error; err != nil {
			t.Fatalf("发布子网失败: %v", err)
		}
	}

	node := mustCreateSDWANNode(t, svc, p, "SN-CERT-1")
	mustSeedSDWANEnrollment(t, db, p.TenantID, node.ID, "SN-CERT-1")
	mustBindSDWANNode(t, db, p.TenantID, node.ID, net.ID, "10.90.0.11", "joining")
	if err := db.Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND node_id = ? AND network_id = ?", p.TenantID, node.ID, net.ID).
		Update("subnet_id", own.ID).Error; err != nil {
		t.Fatalf("绑定本节点子网失败: %v", err)
	}

	res, err := svc.ApproveSDWANNode(ctx, node.ID, &SDWANApproveNodeReq{NetworkIDs: []uint64{net.ID}, LifetimeDays: 30}, p)
	if err != nil {
		t.Fatalf("审批节点失败: %v", err)
	}
	if len(res.Credentials) != 1 {
		t.Fatalf("期望 1 张数据面证书，实际 %d", len(res.Credentials))
	}
	cred := res.Credentials[0]

	parsed, _, err := cert.UnmarshalCertificateFromPEM([]byte(cred.CertPEM))
	if err != nil {
		t.Fatalf("解析 Nebula 证书扩展失败: %v", err)
	}
	certCIDRs := make([]string, 0, len(parsed.Networks()))
	for _, p := range parsed.Networks() {
		certCIDRs = append(certCIDRs, p.String())
	}
	for _, want := range []string{"10.90.0.11/32", "10.90.0.11/16"} {
		if !slices.Contains(certCIDRs, want) {
			t.Fatalf("证书网段缺少 %s，实际 %v", want, certCIDRs)
		}
	}
	if slices.Contains(certCIDRs, "10.90.3.0/24") || slices.Contains(certCIDRs, "10.90.0.0/16") {
		t.Fatalf("证书不应包含子网或网络地址形式条目，实际 %v", certCIDRs)
	}

	// 编译数据面配置：能通过即说明证书口径与 tun.routes 口径已对齐。
	// 该节点持有 VIP，按灯塔角色构建可跳过外部灯塔依赖。
	if _, _, err := svc.buildSDWANConfigSpec(ctx, p.TenantID, net, &entity.SDWANNodeNetwork{
		NodeID:    node.ID,
		NetworkID: net.ID,
		VirtualIP: cred.VirtualIP,
		Role:      "lighthouse",
	}); err != nil {
		t.Fatalf("数据面配置构建失败: %v", err)
	}
}

// TestSDWANConfigRoutesCoveredByCert 回归：证书 networks 必须覆盖全部 tun.routes，
// 否则 Nebula 拒绝启动（"entry N.route in tun.routes is not contained within the
// configured vpn networks"）。这里直接用 nebula 的校验器复现该约束。
func TestSDWANConfigRoutesCoveredByCert(t *testing.T) {
	networks, err := sdwanCertNetworkPrefixes("10.88.0.11", "10.88.0.0/16", []string{"10.88.2.0/24"})
	if err != nil {
		t.Fatalf("生成证书网段失败: %v", err)
	}
	_, validateNetworks := sdwanConfigRoutePrefixes("10.88.0.0/16", []string{"10.88.2.0/24"})
	spec := &nebula.ConfigSpec{
		PKI:        nebula.PKI{CA: "pki/ca.crt", Cert: "pki/host.crt", Key: "pki/host.key"},
		Lighthouse: nebula.Lighthouse{Hosts: []string{"10.88.0.1"}},
		Listen:     nebula.Listen{Host: "0.0.0.0", Port: 4242},
		Tun: nebula.Tun{
			Dev:    "sdwtest0",
			Routes: []nebula.TunRoute{{Route: "10.88.0.0/16", MTU: 1300}, {Route: "10.88.2.0/24", MTU: 1300}},
		},
		Logging: nebula.Logging{Level: "info", Format: "text"},
	}
	if err := spec.ValidateWith(validateNetworks); err != nil {
		t.Fatalf("控制面自身校验失败: %v", err)
	}
	if err := spec.ValidateWith(networks); err != nil {
		t.Fatalf("证书网段未覆盖 tun.routes: %v", err)
	}
	// 旧行为（仅 VIP /32）必须被拦截，防止回归。
	if err := spec.ValidateWith(networks[:1]); err == nil {
		t.Fatal("仅 /32 的网络集合本应被拒绝")
	}
}

// TestSDWANNodeSubnetCIDRsFiltered 校验节点子网过滤：
// 本节点绑定的子网始终可用；未被任何节点绑定的子网对该节点可用；
// 已被其它节点绑定的子网不下发给本节点（最小授权）。
func TestSDWANNodeSubnetCIDRsFiltered(t *testing.T) {
	rows := []sdwanSubnetBindingRow{
		{CIDR: "10.88.1.0/24", BoundNodes: []uint64{1}},    // 本节点
		{CIDR: "10.88.2.0/24", BoundNodes: []uint64{2}},    // 其它节点
		{CIDR: "10.88.3.0/24", BoundNodes: nil},            // 无人绑定
		{CIDR: "10.88.4.0/24", BoundNodes: []uint64{1, 2}}, // 共享
	}
	got := sdwanNodeSubnetCIDRs(rows, 1)
	want := []string{"10.88.1.0/24", "10.88.3.0/24", "10.88.4.0/24"}
	if len(got) != len(want) {
		t.Fatalf("结果 %v，期望 %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("结果 %v，期望 %v", got, want)
		}
	}
}
