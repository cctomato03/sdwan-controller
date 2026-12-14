package api

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ---------------------------------------------------------------------------
// 安全域
// ---------------------------------------------------------------------------

// ListSDWANSecurityDomains 安全域分页列表。
func (h *Handler) ListSDWANSecurityDomains(c *gin.Context) {
	var q service.SDWANSecurityDomainQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANSecurityDomains(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANSecurityDomain 创建安全域。
func (h *Handler) CreateSDWANSecurityDomain(c *gin.Context) {
	var req service.SDWANSecurityDomainReq
	if !bindJSON(c, &req) {
		return
	}
	domain, err := h.Svc.CreateSDWANSecurityDomain(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, domain)
}

// GetSDWANSecurityDomain 安全域详情。
func (h *Handler) GetSDWANSecurityDomain(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	domain, err := h.Svc.GetSDWANSecurityDomain(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, domain)
}

// UpdateSDWANSecurityDomain 修改安全域。
func (h *Handler) UpdateSDWANSecurityDomain(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANSecurityDomainReq
	if !bindJSON(c, &req) {
		return
	}
	domain, err := h.Svc.UpdateSDWANSecurityDomain(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, domain)
}

// DeleteSDWANSecurityDomain 删除安全域。
func (h *Handler) DeleteSDWANSecurityDomain(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANSecurityDomain(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ---------------------------------------------------------------------------
// 策略
// ---------------------------------------------------------------------------

// ListSDWANPolicies 策略分页列表。
func (h *Handler) ListSDWANPolicies(c *gin.Context) {
	var q service.SDWANPolicyQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANPolicies(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANPolicy 创建策略。
func (h *Handler) CreateSDWANPolicy(c *gin.Context) {
	var req service.SDWANPolicyReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANPolicy(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// GetSDWANPolicy 策略详情。
func (h *Handler) GetSDWANPolicy(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	row, err := h.Svc.GetSDWANPolicy(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// UpdateSDWANPolicy 修改策略。
func (h *Handler) UpdateSDWANPolicy(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANPolicyReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.UpdateSDWANPolicy(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// DeleteSDWANPolicy 删除策略。
func (h *Handler) DeleteSDWANPolicy(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANPolicy(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ---------------------------------------------------------------------------
// 临时授权
// ---------------------------------------------------------------------------

// ListSDWANTempGrants 临时授权分页列表。
func (h *Handler) ListSDWANTempGrants(c *gin.Context) {
	var q service.SDWANGrantQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANTempGrants(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANTempGrant 创建临时授权。
func (h *Handler) CreateSDWANTempGrant(c *gin.Context) {
	var req service.SDWANTempGrantReq
	if !bindJSON(c, &req) {
		return
	}
	grant, err := h.Svc.CreateSDWANTempGrant(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, grant)
}

// GetSDWANTempGrant 临时授权详情。
func (h *Handler) GetSDWANTempGrant(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	grant, err := h.Svc.GetSDWANTempGrant(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, grant)
}

// RevokeSDWANTempGrant 撤销临时授权。
func (h *Handler) RevokeSDWANTempGrant(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.RevokeSDWANTempGrant(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ---------------------------------------------------------------------------
// 逃生授权
// ---------------------------------------------------------------------------

// ListSDWANEscapeGrants 逃生授权分页列表。
func (h *Handler) ListSDWANEscapeGrants(c *gin.Context) {
	var q service.SDWANGrantQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANEscapeGrants(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// CreateSDWANEscapeGrant 创建逃生授权。
func (h *Handler) CreateSDWANEscapeGrant(c *gin.Context) {
	var req service.SDWANEscapeGrantReq
	if !bindJSON(c, &req) {
		return
	}
	grant, err := h.Svc.CreateSDWANEscapeGrant(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, grant)
}

// RevokeSDWANEscapeGrant 撤销逃生授权。
func (h *Handler) RevokeSDWANEscapeGrant(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.RevokeSDWANEscapeGrant(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ---------------------------------------------------------------------------
// 过期授权回收
// ---------------------------------------------------------------------------

// ReclaimSDWANExpiredGrants 回收当前租户已过期的临时/逃生授权。
func (h *Handler) ReclaimSDWANExpiredGrants(c *gin.Context) {
	n, err := h.Svc.ReclaimSDWANExpiredGrants(c.Request.Context(), principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, gin.H{"reclaimed": n})
}
