package bootstrap

import (
	"github.com/cctomato03/sdwan-controller/internal/logger"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
)

// sdwanPolicyObserver 记录策略拒绝事件。决策热路径上不写库、不打指标。
type sdwanPolicyObserver struct{}

func (sdwanPolicyObserver) Observe(req *policy.Request, decision policy.Decision) {
	if decision.Allow || req == nil {
		return
	}
	if decision.CrossTenant {
		logger.S().Warnw("SDWAN 跨租户访问被拒绝",
			"tenantId", req.TenantID,
			"srcNodeId", req.SrcNodeID, "dstNodeId", req.DstNodeID,
			"srcIp", req.SrcIP, "dstIp", req.DstIP,
			"reason", decision.Reason)
		return
	}
	logger.S().Debugw("SDWAN 访问被拒绝",
		"tenantId", req.TenantID,
		"srcNodeId", req.SrcNodeID, "dstNodeId", req.DstNodeID,
		"reason", decision.Reason)
}
