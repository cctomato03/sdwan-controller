package policy

import (
	"testing"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

func TestValidatePolicyAcceptsCompilableRules(t *testing.T) {
	p := entity.SDWANPolicy{
		TenantID: 1, Name: "allow-ssh", Kind: KindACL,
		SrcCIDR: "10.0.0.0/8", DstCIDR: "10.1.0.0/16", Protocol: "tcp", Ports: "22",
		Action: ActionAllow, Priority: 10, NetworkIDs: "1,2",
	}
	if err := ValidatePolicy(p); err != nil {
		t.Fatalf("合法策略应通过校验: %v", err)
	}
}

func TestValidatePolicyRejectsBadRows(t *testing.T) {
	cases := []struct {
		name string
		mod  func(*entity.SDWANPolicy)
	}{
		{"bad-action", func(p *entity.SDWANPolicy) { p.Action = "permit" }},
		{"bad-protocol", func(p *entity.SDWANPolicy) { p.Protocol = "sctp" }},
		{"bad-src-cidr", func(p *entity.SDWANPolicy) { p.SrcCIDR = "10.0.0.0/33" }},
		{"bad-ports", func(p *entity.SDWANPolicy) { p.Ports = "70000" }},
		{"bad-kind", func(p *entity.SDWANPolicy) { p.Kind = "acl-v2" }},
		{"bad-subject", func(p *entity.SDWANPolicy) { p.Subject = `{"roles":` }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := entity.SDWANPolicy{TenantID: 1, Name: "p", Kind: KindACL, Action: ActionAllow, Protocol: "tcp"}
			tc.mod(&p)
			if err := ValidatePolicy(p); err == nil {
				t.Fatalf("%s 应被拒绝", tc.name)
			}
		})
	}
}

func TestValidatePolicyNonAccessKinds(t *testing.T) {
	for _, kind := range []string{KindRelay, KindRoute, KindNAT} {
		if err := ValidatePolicy(entity.SDWANPolicy{TenantID: 1, Kind: kind, Action: ActionRelay}); err != nil {
			t.Fatalf("非访问决策类型 %s 应只校验类型: %v", kind, err)
		}
	}
}

func TestValidateSecurityDomain(t *testing.T) {
	ok := entity.SDWANSecurityDomain{TenantID: 1, Name: "办公区", Code: "office", DefaultAction: "allow"}
	if err := ValidateSecurityDomain(ok); err != nil {
		t.Fatalf("合法安全域应通过: %v", err)
	}
	bad := []entity.SDWANSecurityDomain{
		{TenantID: 1, Code: "x"},
		{TenantID: 1, Name: "x"},
		{TenantID: 1, Name: "x", Code: "c", DefaultAction: "drop"},
	}
	for i, d := range bad {
		if err := ValidateSecurityDomain(d); err == nil {
			t.Fatalf("case %d 应被拒绝", i)
		}
	}
}
