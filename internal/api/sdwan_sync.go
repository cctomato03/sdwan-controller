package api

// SDWAN 控制器间同步（指标 7/36）：
//
//	POST /api/v1/internal/controller-sync/push   对等体入站推送（凭 X-Sdwan-Sync-Token 认证）
//	POST /api/v1/sdwan/controller-peers/sync/run 管理员手动触发一轮出站同步
//
// 入站端点不依赖用户登录态，只校验共享令牌；未配置令牌时整体 403（fail closed）。

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// sdwanSyncTokenHeader 与 service 层约定一致的同步令牌头。
const sdwanSyncTokenHeader = "X-Sdwan-Sync-Token"

// 同步专用业务错误码，与通用参数错误区分，便于日志排查。
const (
	codeSyncForbidden      = 70701
	codeSyncTenantMismatch = 70702
)

// PushSDWANControllerSync 处理对等体入站推送。
func (h *Handler) PushSDWANControllerSync(c *gin.Context) {
	got := c.GetHeader(sdwanSyncTokenHeader)
	want := ""
	if h.Svc.Cfg != nil && h.Svc.Cfg.SDWAN.Enabled {
		want = h.Svc.Cfg.SDWAN.Controller.SyncToken
	}
	if !service.VerifySDWANSyncToken(got, want) {
		// 未配置令牌或不匹配：统一 403，不区分原因（不泄露部署细节）。
		response.FailCode(c, codeSyncForbidden, "同步令牌校验失败")
		return
	}
	var req service.SDWANSyncSnapshot
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	// 接收端强制使用本控制器配置的租户，忽略载荷里的 tenantId，
	// 避免跨租户数据越权写入。
	tenantID := uint64(1)
	if h.Svc.Cfg != nil && h.Svc.Cfg.Tenant.DefaultID > 0 {
		tenantID = h.Svc.Cfg.Tenant.DefaultID
	}
	if req.TenantID != 0 && req.TenantID != tenantID {
		response.FailCode(c, codeSyncTenantMismatch, "同步快照租户与本控制器不一致")
		return
	}
	res, err := h.Svc.ApplySDWANSyncSnapshot(c.Request.Context(), tenantID, &req)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, res)
}

// TriggerSDWANControllerSync 管理员手动触发一轮出站同步（幂等）。
func (h *Handler) TriggerSDWANControllerSync(c *gin.Context) {
	p := principal.Must(c)
	pushed, err := h.Svc.SyncSDWANControllerPeersOnce(c.Request.Context(), p.TenantID)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, gin.H{"pushed": pushed})
}
