package service

import (
	"context"
	"strconv"
	"testing"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
)

// TestSDWANConfigFirewallByPolicy 覆盖指标 25/26/30：deny-default 网络把
// ACL 策略里的 allow 规则编译成 Nebula 入站/出站放行规则（端口级 ACL 数据面强制）。
func TestSDWANConfigFirewallByPolicy(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "fwpol", "10.61.0.0/24", "deny")
	p := f.p
	ctx := context.Background()
	if err := f.db.AutoMigrate(&entity.SDWANPolicy{}); err != nil {
		t.Fatalf("建策略表失败: %v", err)
	}

	// 建一条 allow 策略：源 10.0.0.0/8 → 目的 10.61.0.0/24，tcp/443，绑定到 f.network
	row := &entity.SDWANPolicy{
		TenantID:   p.TenantID,
		Name:       "allow-tcp-443",
		Kind:       policy.KindACL,
		SrcCIDR:    "10.0.0.0/8",
		DstCIDR:    "10.61.0.0/24",
		Protocol:   "tcp",
		Ports:      "443",
		Action:     policy.ActionAllow,
		Priority:   100,
		NetworkIDs: strconv.FormatUint(f.network.ID, 10),
		Enabled:    true,
	}
	if err := f.db.Create(row).Error; err != nil {
		t.Fatalf("建 allow 策略失败: %v", err)
	}

	inbound, outbound, err := f.svc.sdwanConfigFirewallByPolicy(ctx, p.TenantID, f.network.ID)
	if err != nil {
		t.Fatalf("编译策略防火墙失败: %v", err)
	}
	if len(inbound) != 1 {
		t.Fatalf("入站规则数 = %d, want 1", len(inbound))
	}
	if len(outbound) != 1 {
		t.Fatalf("出站规则数 = %d, want 1", len(outbound))
	}
	in := inbound[0]
	if in.CIDR != "10.0.0.0/8" {
		t.Errorf("inbound.CIDR = %q, want 10.0.0.0/8", in.CIDR)
	}
	if in.LocalCIDR != "10.61.0.0/24" {
		t.Errorf("inbound.LocalCIDR = %q, want 10.61.0.0/24", in.LocalCIDR)
	}
	if in.Port != "443" || in.Proto != "tcp" {
		t.Errorf("inbound = port %q proto %q, want 443/tcp", in.Port, in.Proto)
	}
	out := outbound[0]
	if out.CIDR != "10.61.0.0/24" {
		t.Errorf("outbound.CIDR = %q, want 10.61.0.0/24", out.CIDR)
	}
	if out.LocalCIDR != "10.0.0.0/8" {
		t.Errorf("outbound.LocalCIDR = %q, want 10.0.0.0/8", out.LocalCIDR)
	}
}

// TestSDWANConfigFirewallByPolicyDenyOnly 保证 deny/reject 策略不产生放行规则
// （Nebula 白名单模型下由「未命中即丢弃」天然拒绝）。
func TestSDWANConfigFirewallByPolicyDenyOnly(t *testing.T) {
	f := newSDWANConfigMemberFixture(t, "fwdeny", "10.62.0.0/24", "deny")
	ctx := context.Background()
	if err := f.db.AutoMigrate(&entity.SDWANPolicy{}); err != nil {
		t.Fatalf("建策略表失败: %v", err)
	}

	row := &entity.SDWANPolicy{
		TenantID:   f.p.TenantID,
		Name:       "deny-all",
		Kind:       policy.KindACL,
		SrcCIDR:    "10.0.0.0/8",
		DstCIDR:    "10.62.0.0/24",
		Protocol:   "tcp",
		Ports:      "any",
		Action:     policy.ActionDeny,
		Priority:   100,
		NetworkIDs: strconv.FormatUint(f.network.ID, 10),
		Enabled:    true,
	}
	if err := f.db.Create(row).Error; err != nil {
		t.Fatalf("建 deny 策略失败: %v", err)
	}
	inbound, outbound, err := f.svc.sdwanConfigFirewallByPolicy(ctx, f.p.TenantID, f.network.ID)
	if err != nil {
		t.Fatalf("编译失败: %v", err)
	}
	if len(inbound) != 0 || len(outbound) != 0 {
		t.Fatalf("deny 策略不应产生放行规则: in=%d out=%d", len(inbound), len(outbound))
	}
}

// TestSDWANPolicyPortProtoHelpers 覆盖端口拆分与协议归一化边界。
func TestSDWANPolicyPortProtoHelpers(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", []string{"any"}},
		{"*", []string{"any"}},
		{"any", []string{"any"}},
		{"443", []string{"443"}},
		{"80,443,8000-9000", []string{"80", "443", "8000-9000"}},
		{" 80 , 443 ", []string{"80", "443"}},
	}
	for _, c := range cases {
		got := sdwanPolicyPorts(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("ports(%q) = %v, want %v", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("ports(%q)[%d] = %q, want %q", c.in, i, got[i], c.want[i])
			}
		}
	}
	if p := sdwanPolicyProto(""); p != "any" {
		t.Errorf("proto(\"\") = %q", p)
	}
	if p := sdwanPolicyProto("UDP"); p != "udp" {
		t.Errorf("proto(UDP) = %q", p)
	}
	if p := sdwanPolicyProto("gre"); p != "any" {
		t.Errorf("proto(gre) = %q", p)
	}
	if !sdwanPolicyAppliesToNetwork("", 5) || !sdwanPolicyAppliesToNetwork("*", 5) || !sdwanPolicyAppliesToNetwork("3,5,7", 5) {
		t.Error("networkID 匹配失败")
	}
	if sdwanPolicyAppliesToNetwork("3,7", 5) {
		t.Error("不匹配的网络应返回 false")
	}
}
