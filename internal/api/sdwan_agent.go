package api

import (
	"errors"
	"io"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// SDWANEnrollStatus 公开入网状态查询（仅凭 ZTP 令牌 + SN）。
func (h *Handler) SDWANEnrollStatus(c *gin.Context) {
	var req service.SDWANEnrollStatusReq
	if !bindJSON(c, &req) {
		return
	}
	result, err := h.Svc.SDWANEnrollStatus(c.Request.Context(), &req)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// ClaimSDWANEnrollment 公开一次性领取入网凭据与长期 Agent 令牌。
func (h *Handler) ClaimSDWANEnrollment(c *gin.Context) {
	var req service.SDWANEnrollClaimReq
	if !bindJSON(c, &req) {
		return
	}
	result, err := h.Svc.ClaimSDWANEnrollment(c.Request.Context(), &req, c.ClientIP())
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// RotateSDWANNodeAgentToken 轮换节点 Agent 令牌（明文仅返回一次）。
func (h *Handler) RotateSDWANNodeAgentToken(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANAgentTokenReq
	if !bindJSON(c, &req) {
		return
	}
	issued, err := h.Svc.RotateSDWANNodeAgentToken(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, issued)
}

// RearmSDWANNodeClaim 重新发放一次入网凭据领取机会。
//
// 请求体可选：为空时自动签发新的 ZTP 令牌，也可通过 tokenId 指定已有令牌。
func (h *Handler) RearmSDWANNodeClaim(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANClaimRearmReq
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.Fail(c, errs.InvalidErr(err))
		return
	}
	result, err := h.Svc.RearmSDWANNodeClaim(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// HeartbeatSDWANAgent Agent 心跳（主体来自 NodeAuth 中间件）。
func (h *Handler) HeartbeatSDWANAgent(c *gin.Context) {
	var req service.SDWANAgentHeartbeatReq
	if !bindJSON(c, &req) {
		return
	}
	result, err := h.Svc.HeartbeatForAgent(c.Request.Context(), &req, principal.MustAgent(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// PullSDWANAgentConfig Agent 拉取节点配置（主体来自 NodeAuth 中间件）。
//
// 使用 POST 而非 GET：拉取会把投递状态推进到 delivered，属于有副作用的操作。
func (h *Handler) PullSDWANAgentConfig(c *gin.Context) {
	var req service.SDWANAgentConfigReq
	if !bindJSON(c, &req) {
		return
	}
	result, err := h.Svc.PullSDWANAgentConfig(c.Request.Context(), &req, principal.MustAgent(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// AckSDWANAgentConfig Agent 回执配置应用结果（主体来自 NodeAuth 中间件）。
func (h *Handler) AckSDWANAgentConfig(c *gin.Context) {
	var req service.SDWANConfigAckReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.AckSDWANAgentConfig(c.Request.Context(), &req, principal.MustAgent(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// RefreshSDWANAgentCredentials Agent 刷新已签发证书材料（主体来自 NodeAuth 中间件）。
func (h *Handler) RefreshSDWANAgentCredentials(c *gin.Context) {
	result, err := h.Svc.RefreshSDWANAgentCredentials(c.Request.Context(), principal.MustAgent(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}
