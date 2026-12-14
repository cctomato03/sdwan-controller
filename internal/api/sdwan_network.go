package api

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// subnetPathID 解析子网路径参数 :subnetId。
func subnetPathID(c *gin.Context) (uint64, bool) {
	v, err := strconv.ParseUint(c.Param("subnetId"), 10, 64)
	if err != nil || v == 0 {
		response.Fail(c, errs.InvalidErr(err))
		return 0, false
	}
	return v, true
}

// ListSDWANNetworks 虚拟网络分页列表。
func (h *Handler) ListSDWANNetworks(c *gin.Context) {
	var q struct {
		Keyword  string `form:"keyword"`
		Status   *int   `form:"status"` // 省略不过滤；0 停用 / 1 启用
		Page     int    `form:"page"`
		PageSize int    `form:"pageSize"`
	}
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANNetworks(c.Request.Context(), q.Keyword, q.Status, q.Page, q.PageSize, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANNetwork 创建虚拟网络。
func (h *Handler) CreateSDWANNetwork(c *gin.Context) {
	var req service.SDWANNetworkReq
	if !bindJSON(c, &req) {
		return
	}
	network, err := h.Svc.CreateSDWANNetwork(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, network)
}

// GetSDWANNetwork 虚拟网络详情。
func (h *Handler) GetSDWANNetwork(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	network, err := h.Svc.GetSDWANNetwork(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, network)
}

// UpdateSDWANNetwork 修改虚拟网络。
func (h *Handler) UpdateSDWANNetwork(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANNetworkReq
	if !bindJSON(c, &req) {
		return
	}
	network, err := h.Svc.UpdateSDWANNetwork(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, network)
}

// DeleteSDWANNetwork 删除虚拟网络。
func (h *Handler) DeleteSDWANNetwork(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANNetwork(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ListSDWANSubnets 子网列表（不分页）。
func (h *Handler) ListSDWANSubnets(c *gin.Context) {
	networkID, ok := pathID(c)
	if !ok {
		return
	}
	list, err := h.Svc.ListSDWANSubnets(c.Request.Context(), networkID, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, list)
}

// CreateSDWANSubnet 创建子网。
func (h *Handler) CreateSDWANSubnet(c *gin.Context) {
	networkID, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANSubnetReq
	if !bindJSON(c, &req) {
		return
	}
	subnet, err := h.Svc.CreateSDWANSubnet(c.Request.Context(), networkID, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, subnet)
}

// UpdateSDWANSubnet 修改子网。
func (h *Handler) UpdateSDWANSubnet(c *gin.Context) {
	networkID, ok := pathID(c)
	if !ok {
		return
	}
	subnetID, ok := subnetPathID(c)
	if !ok {
		return
	}
	var req service.SDWANSubnetReq
	if !bindJSON(c, &req) {
		return
	}
	subnet, err := h.Svc.UpdateSDWANSubnet(c.Request.Context(), networkID, subnetID, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, subnet)
}

// DeleteSDWANSubnet 删除子网。
func (h *Handler) DeleteSDWANSubnet(c *gin.Context) {
	networkID, ok := pathID(c)
	if !ok {
		return
	}
	subnetID, ok := subnetPathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANSubnet(c.Request.Context(), networkID, subnetID, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}
