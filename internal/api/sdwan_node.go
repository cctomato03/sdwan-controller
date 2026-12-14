package api

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ListSDWANNodes 节点分页列表。
func (h *Handler) ListSDWANNodes(c *gin.Context) {
	var q struct {
		Keyword  string `form:"keyword"`
		Status   string `form:"status"`
		Page     int    `form:"page"`
		PageSize int    `form:"pageSize"`
	}
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANNodes(c.Request.Context(), q.Keyword, q.Status, q.Page, q.PageSize, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANNode 创建节点。
func (h *Handler) CreateSDWANNode(c *gin.Context) {
	var req service.SDWANNodeReq
	if !bindJSON(c, &req) {
		return
	}
	node, err := h.Svc.CreateSDWANNode(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, node)
}

// GetSDWANNode 节点详情。
func (h *Handler) GetSDWANNode(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	node, err := h.Svc.GetSDWANNode(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, node)
}

// UpdateSDWANNode 修改节点。
func (h *Handler) UpdateSDWANNode(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANNodeReq
	if !bindJSON(c, &req) {
		return
	}
	node, err := h.Svc.UpdateSDWANNode(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, node)
}

// DeleteSDWANNode 删除节点。
func (h *Handler) DeleteSDWANNode(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANNode(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// CreateSDWANEnrollmentToken 签发入网令牌（明文仅返回一次）。
func (h *Handler) CreateSDWANEnrollmentToken(c *gin.Context) {
	var req service.SDWANEnrollmentTokenReq
	if !bindJSON(c, &req) {
		return
	}
	issued, err := h.Svc.CreateSDWANEnrollmentToken(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, issued)
}

// ListSDWANEnrollmentTokens 入网令牌分页列表。
func (h *Handler) ListSDWANEnrollmentTokens(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "0"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "0"))
	list, total, err := h.Svc.ListSDWANEnrollmentTokens(c.Request.Context(), page, pageSize, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, page, pageSize)
}

// RevokeSDWANEnrollmentToken 吊销入网令牌。
func (h *Handler) RevokeSDWANEnrollmentToken(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.RevokeSDWANEnrollmentToken(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// SubmitSDWANEnrollment Agent 凭令牌入网（公开接口，不读取登录主体）。
func (h *Handler) SubmitSDWANEnrollment(c *gin.Context) {
	var req service.SDWANEnrollmentSubmitReq
	if !bindJSON(c, &req) {
		return
	}
	result, err := h.Svc.SubmitSDWANEnrollment(c.Request.Context(), &req, c.ClientIP())
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// ApproveSDWANNode 审批节点并签发证书。
func (h *Handler) ApproveSDWANNode(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANApproveNodeReq
	if !bindJSON(c, &req) {
		return
	}
	result, err := h.Svc.ApproveSDWANNode(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// RenewSDWANNodeCert 续期节点数据面证书。
func (h *Handler) RenewSDWANNodeCert(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		NetworkID    uint64 `json:"networkId,string"`
		LifetimeDays int    `json:"lifetimeDays"`
	}
	if !bindJSON(c, &req) {
		return
	}
	var lifetime time.Duration
	if req.LifetimeDays > 0 {
		lifetime = time.Duration(req.LifetimeDays) * 24 * time.Hour
	}
	credential, err := h.Svc.RenewSDWANNodeCert(c.Request.Context(), id, req.NetworkID, lifetime, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, credential)
}

// nodeNetworkPathID 解析节点-网络绑定路径参数 :networkId。
func nodeNetworkPathID(c *gin.Context) (uint64, bool) {
	v, err := strconv.ParseUint(c.Param("networkId"), 10, 64)
	if err != nil || v == 0 {
		response.Fail(c, errs.InvalidErr(err))
		return 0, false
	}
	return v, true
}

// SetSDWANNodeNetworkRole 调整节点在某虚拟网络中的角色。
func (h *Handler) SetSDWANNodeNetworkRole(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	networkID, ok := nodeNetworkPathID(c)
	if !ok {
		return
	}
	var req struct {
		Role string `json:"role" binding:"required,max=32"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.SetSDWANNodeNetworkRole(c.Request.Context(), id, networkID, req.Role, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// SetSDWANNodeForcedRelay 配置/清除节点的强制中继（relayNodeId=0 表示清除）。
func (h *Handler) SetSDWANNodeForcedRelay(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	networkID, ok := nodeNetworkPathID(c)
	if !ok {
		return
	}
	var req struct {
		RelayNodeID uint64 `json:"relayNodeId,string"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.SetSDWANNodeForcedRelay(c.Request.Context(), id, networkID, req.RelayNodeID, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// BlockSDWANNode 阻断节点。
func (h *Handler) BlockSDWANNode(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason" binding:"max=255"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.BlockSDWANNode(c.Request.Context(), id, req.Reason, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// RevokeSDWANNode 吊销节点。
func (h *Handler) RevokeSDWANNode(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.RevokeSDWANNode(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ListSDWANCerts 证书分页列表。
func (h *Handler) ListSDWANCerts(c *gin.Context) {
	var q service.SDWANCertQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANCerts(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}
