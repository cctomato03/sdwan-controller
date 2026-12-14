package api

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ListSDWANEgressRoutes 出口地址映射列表（指标 21）。
func (h *Handler) ListSDWANEgressRoutes(c *gin.Context) {
	networkID, ok := pathID(c)
	if !ok {
		return
	}
	list, err := h.Svc.ListSDWANEgressRoutes(c.Request.Context(), networkID, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, list)
}

// CreateSDWANEgressRoute 新增出口地址映射。
func (h *Handler) CreateSDWANEgressRoute(c *gin.Context) {
	networkID, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANEgressRouteReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANEgressRoute(c.Request.Context(), networkID, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// DeleteSDWANEgressRoute 删除出口地址映射。
func (h *Handler) DeleteSDWANEgressRoute(c *gin.Context) {
	networkID, ok := pathID(c)
	if !ok {
		return
	}
	routeID := queryID(c, "routeId")
	if routeID == 0 {
		response.Fail(c, errs.Invalid("routeId 不能为空"))
		return
	}
	if err := h.Svc.DeleteSDWANEgressRoute(c.Request.Context(), networkID, routeID, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}
