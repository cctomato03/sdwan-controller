package api

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// CompileSDWANNodeConfig 编译节点配置并生成下发版本。
func (h *Handler) CompileSDWANNodeConfig(c *gin.Context) {
	var req service.SDWANConfigCompileReq
	if !bindJSON(c, &req) {
		return
	}
	bundle, err := h.Svc.CompileSDWANNodeConfig(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, bundle)
}

// DeliverSDWANConfig 下发配置给节点。
func (h *Handler) DeliverSDWANConfig(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	delivery, err := h.Svc.DeliverSDWANConfig(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, delivery)
}

// AckSDWANConfigDelivery 确认配置下发结果。
func (h *Handler) AckSDWANConfigDelivery(c *gin.Context) {
	var req service.SDWANConfigAckReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.AckSDWANConfigDelivery(c.Request.Context(), &req, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ListSDWANConfigDeliveries 配置下发记录分页列表。
func (h *Handler) ListSDWANConfigDeliveries(c *gin.Context) {
	var q service.SDWANConfigDeliveryQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANConfigDeliveries(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}
