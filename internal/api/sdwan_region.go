package api

// 本文件覆盖 WS4-4b 的区域（region）与控制器对等体（controller peer）管理接口。
// 权限：读接口 sdwan:ha:list，写接口 sdwan:ha:update（见 router 注册处）。
// 对等体的同步令牌只在写入时接收，任何响应都不回显（实体字段 json:"-"）。

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ListSDWANRegions 区域分页列表。
func (h *Handler) ListSDWANRegions(c *gin.Context) {
	var q service.SDWANRegionQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANRegions(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANRegion 创建区域。
func (h *Handler) CreateSDWANRegion(c *gin.Context) {
	var req service.SDWANRegionReq
	if !bindJSON(c, &req) {
		return
	}
	region, err := h.Svc.CreateSDWANRegion(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, region)
}

// GetSDWANRegion 区域详情。
func (h *Handler) GetSDWANRegion(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	region, err := h.Svc.GetSDWANRegion(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, region)
}

// UpdateSDWANRegion 修改区域。
func (h *Handler) UpdateSDWANRegion(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANRegionReq
	if !bindJSON(c, &req) {
		return
	}
	region, err := h.Svc.UpdateSDWANRegion(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, region)
}

// DeleteSDWANRegion 删除区域（存在子区域/对等体/有效租约时拒绝）。
func (h *Handler) DeleteSDWANRegion(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANRegion(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ListSDWANControllerPeers 控制器对等体分页列表。
func (h *Handler) ListSDWANControllerPeers(c *gin.Context) {
	var q service.SDWANControllerPeerQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANControllerPeers(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANControllerPeer 创建控制器对等体。
func (h *Handler) CreateSDWANControllerPeer(c *gin.Context) {
	var req service.SDWANControllerPeerReq
	if !bindJSON(c, &req) {
		return
	}
	peer, err := h.Svc.CreateSDWANControllerPeer(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, peer)
}

// GetSDWANControllerPeer 控制器对等体详情。
func (h *Handler) GetSDWANControllerPeer(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	peer, err := h.Svc.GetSDWANControllerPeer(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, peer)
}

// UpdateSDWANControllerPeer 修改控制器对等体。
func (h *Handler) UpdateSDWANControllerPeer(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANControllerPeerReq
	if !bindJSON(c, &req) {
		return
	}
	peer, err := h.Svc.UpdateSDWANControllerPeer(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, peer)
}

// DeleteSDWANControllerPeer 删除控制器对等体。
func (h *Handler) DeleteSDWANControllerPeer(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANControllerPeer(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// RecordSDWANControllerPeerSync 记录对等体同步版本与时间（版本不允许回退）。
func (h *Handler) RecordSDWANControllerPeerSync(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANControllerPeerSyncReq
	if !bindJSON(c, &req) {
		return
	}
	peer, err := h.Svc.RecordSDWANControllerPeerSync(c.Request.Context(), id, req.Version, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, peer)
}
