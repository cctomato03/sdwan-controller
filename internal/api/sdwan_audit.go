package api

// 本文件覆盖 WS3 的审计 HTTP 入口：
//   - 节点上报数据记录（单条与批量；后者全有或全无）；
//   - 管理侧查询审计链、校验链完整性、查询数据记录。
//
// 审计链校验属于全租户范围操作，必须显式携带租户上下文，不允许空租户调用。

import (
	"errors"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// AppendSDWANDataRecord 节点上报数据记录。
func (h *Handler) AppendSDWANDataRecord(c *gin.Context) {
	var req service.SDWANDataRecordAppendReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.AppendSDWANDataRecord(c.Request.Context(), &req, principal.MustAgent(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// AppendSDWANDataRecords 节点批量上报数据记录（全有或全无）。
func (h *Handler) AppendSDWANDataRecords(c *gin.Context) {
	var req service.SDWANDataRecordBatchReq
	if !bindJSON(c, &req) {
		return
	}
	resp, err := h.Svc.AppendSDWANDataRecords(c.Request.Context(), &req, principal.MustAgent(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, resp)
}

// ListSDWANTraces 分页查询审计链记录。
func (h *Handler) ListSDWANTraces(c *gin.Context) {
	var q service.SDWANTraceQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANTraces(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}

// VerifySDWANTraceChain 校验当前租户的审计链完整性。
//
// 断链时服务层返回的错误携带校验明细；HTTP 层保持既有契约不变（code=70604、
// HTTP 400），同时把明细放入错误响应的 data，便于前端直接定位断点。校验通过
// 时仍为 code=0 + data。
func (h *Handler) VerifySDWANTraceChain(c *gin.Context) {
	tenantID := principal.Must(c).TenantID
	if tenantID == 0 {
		response.Fail(c, errs.Invalid("缺少租户上下文"))
		return
	}
	result, err := h.Svc.VerifySDWANTraceChain(c.Request.Context(), tenantID)
	if err != nil {
		detail := result
		var broken *service.SDWANTraceChainBrokenError
		if errors.As(err, &broken) && broken.Detail() != nil {
			detail = broken.Detail()
		}
		if detail != nil && !detail.Valid {
			response.FailData(c, err, detail)
			return
		}
		response.Fail(c, err)
		return
	}
	response.OkData(c, result)
}

// ListSDWANDataRecords 分页查询数据记录。
func (h *Handler) ListSDWANDataRecords(c *gin.Context) {
	var q service.SDWANDataRecordQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, response.BindErr(err))
		return
	}
	list, total, err := h.Svc.ListSDWANDataRecords(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.Page(c, list, total, q.Page, q.PageSize)
}
