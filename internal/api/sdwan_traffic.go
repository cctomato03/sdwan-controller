package api

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ListSDWANTrafficTasks 流量采集任务列表（指标 38 / 40）。
func (h *Handler) ListSDWANTrafficTasks(c *gin.Context) {
	var q service.SDWANTrafficTaskQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, err := h.Svc.ListSDWANTrafficTasks(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, list)
}

// CreateSDWANTrafficTask 新建流量采集任务。
func (h *Handler) CreateSDWANTrafficTask(c *gin.Context) {
	var req service.SDWANTrafficTaskReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANTrafficTask(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// UpdateSDWANTrafficTask 编辑流量采集任务。
func (h *Handler) UpdateSDWANTrafficTask(c *gin.Context) {
	taskID, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANTrafficTaskReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.UpdateSDWANTrafficTask(c.Request.Context(), taskID, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// SetSDWANTrafficTaskStatus 开启/停止流量采集任务。
func (h *Handler) SetSDWANTrafficTaskStatus(c *gin.Context) {
	taskID, ok := pathID(c)
	if !ok {
		return
	}
	var body struct {
		Status string `json:"status" binding:"required"`
	}
	if !bindJSON(c, &body) {
		return
	}
	row, err := h.Svc.SetSDWANTrafficTaskStatus(c.Request.Context(), taskID, body.Status, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// DeleteSDWANTrafficTask 删除流量采集任务。
func (h *Handler) DeleteSDWANTrafficTask(c *gin.Context) {
	taskID, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANTrafficTask(c.Request.Context(), taskID, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ListSDWANTrafficRecords 分页查询流量记录。
func (h *Handler) ListSDWANTrafficRecords(c *gin.Context) {
	var q service.SDWANTrafficRecordQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANTrafficRecords(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// IngestSDWANTrafficRecords 上报一批流量记录（全有或全无）。
func (h *Handler) IngestSDWANTrafficRecords(c *gin.Context) {
	var req service.SDWANTrafficIngestReq
	if !bindJSON(c, &req) {
		return
	}
	resp, err := h.Svc.IngestSDWANTrafficRecords(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, resp)
}
