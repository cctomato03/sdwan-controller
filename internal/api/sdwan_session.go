package api

// 本文件覆盖 WS3-3a 的会话生命周期 HTTP 入口：
//   - Agent 侧：创建会话、续期会话；
//   - 管理侧：会话列表/详情、强制下线、会话追踪、回收过期会话。
//
// 所有管理侧写操作都要求权限点，并在 handler 内强制使用当前主体租户，
// 避免管理接口误用 tenantID=0 的处理全部租户语义。

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// CreateSDWANSession 节点创建访问会话。
func (h *Handler) CreateSDWANSession(c *gin.Context) {
	var req service.SDWANSessionCreateReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANSession(c.Request.Context(), &req, principal.MustAgent(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// RenewSDWANSession 节点续期访问会话。
func (h *Handler) RenewSDWANSession(c *gin.Context) {
	var req service.SDWANSessionRenewReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.RenewSDWANSession(c.Request.Context(), &req, principal.MustAgent(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// ListSDWANSessions 分页查询会话。
func (h *Handler) ListSDWANSessions(c *gin.Context) {
	var q service.SDWANSessionQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANSessions(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// GetSDWANSession 查询单个会话。
func (h *Handler) GetSDWANSession(c *gin.Context) {
	sessionID, ok := pathID(c)
	if !ok {
		return
	}
	row, err := h.Svc.GetSDWANSession(c.Request.Context(), sessionID, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// KickSDWANSession 强制下线会话。
func (h *Handler) KickSDWANSession(c *gin.Context) {
	sessionID, ok := pathID(c)
	if !ok {
		return
	}
	row, err := h.Svc.KickSDWANSession(c.Request.Context(), sessionID, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// TraceSDWANSession 查询某个会话关联的审计链记录。
//
// 会话审计以 TraceID = 会话 ID 关联；复用审计列表的分页与过滤语义。
func (h *Handler) TraceSDWANSession(c *gin.Context) {
	sessionID, ok := pathID(c)
	if !ok {
		return
	}
	var q struct {
		MsgID       string `form:"msgId"`
		ParentMsgID string `form:"parentMsgId"`
		Stage       string `form:"stage"`
		Decision    string `form:"decision"`
		NodeID      uint64 `form:"nodeId"`
		NetworkID   uint64 `form:"networkId"`
		Page        int    `form:"page"`
		PageSize    int    `form:"pageSize"`
	}
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	traceQuery := &service.SDWANTraceQuery{
		TraceID:     strconv.FormatUint(sessionID, 10),
		MsgID:       q.MsgID,
		ParentMsgID: q.ParentMsgID,
		Stage:       q.Stage,
		Decision:    q.Decision,
		NodeID:      q.NodeID,
		NetworkID:   q.NetworkID,
		Page:        q.Page,
		PageSize:    q.PageSize,
	}
	list, total, err := h.Svc.ListSDWANTraces(c.Request.Context(), traceQuery, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// ReclaimSDWANSessions 回收当前租户超过存活宽限期的过期会话。
func (h *Handler) ReclaimSDWANSessions(c *gin.Context) {
	tenantID := principal.Must(c).TenantID
	if tenantID == 0 {
		// 服务层 tenantID=0 表示处理全部租户，管理接口不应触发该语义。
		response.Fail(c, errs.Invalid("缺少租户上下文"))
		return
	}
	n, err := h.Svc.ReclaimSDWANSessions(c.Request.Context(), tenantID)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, gin.H{"reclaimed": n})
}
