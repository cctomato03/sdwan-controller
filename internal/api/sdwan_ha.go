package api

// 本文件覆盖 WS4-4c 的 HA 租约管理端接口。
// 权限：读接口 sdwan:ha:list，强制释放 sdwan:ha:update（见 router 注册处）。
// 对外只暴露 SDWANHALeaseView，租约令牌（token）永不回显。

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ListSDWANHALeases 区域领导租约分页列表。
func (h *Handler) ListSDWANHALeases(c *gin.Context) {
	var q service.SDWANHALeaseQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANHALeases(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// GetSDWANHALease 单个区域的租约详情（无租约时 status=none）。
func (h *Handler) GetSDWANHALease(c *gin.Context) {
	regionID, ok := pathID(c)
	if !ok {
		return
	}
	lease, err := h.Svc.GetSDWANHALease(c.Request.Context(), regionID, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, lease)
}

// ReleaseSDWANHALease 管理端强制释放区域领导租约（运维救援）。
func (h *Handler) ReleaseSDWANHALease(c *gin.Context) {
	regionID, ok := pathID(c)
	if !ok {
		return
	}
	lease, err := h.Svc.ReleaseSDWANHALease(c.Request.Context(), regionID, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, lease)
}
