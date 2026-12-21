package api

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ---------------- 设备型号 ----------------

func (h *Handler) ListSDWANDeviceModels(c *gin.Context) {
	status := -1
	if v := c.Query("status"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			status = n
		}
	}
	var statusPtr *int
	if status >= 0 {
		statusPtr = &status
	}
	rows, err := h.Svc.ListSDWANDeviceModels(c.Request.Context(), principal.Must(c), c.Query("keyword"), statusPtr)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, rows)
}

func (h *Handler) CreateSDWANDeviceModel(c *gin.Context) {
	var req service.SDWANDeviceModelReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANDeviceModel(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

func (h *Handler) UpdateSDWANDeviceModel(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANDeviceModelReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.UpdateSDWANDeviceModel(c.Request.Context(), id, &req, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

func (h *Handler) DeleteSDWANDeviceModel(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANDeviceModel(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ---------------- 仓库 ----------------

func (h *Handler) ListSDWANWarehouses(c *gin.Context) {
	rows, err := h.Svc.ListSDWANWarehouses(c.Request.Context(), principal.Must(c), c.Query("keyword"))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, rows)
}

func (h *Handler) CreateSDWANWarehouse(c *gin.Context) {
	var req service.SDWANWarehouseReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANWarehouse(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

func (h *Handler) UpdateSDWANWarehouse(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANWarehouseReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.UpdateSDWANWarehouse(c.Request.Context(), id, &req, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

func (h *Handler) DeleteSDWANWarehouse(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANWarehouse(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

// ---------------- 库存设备 ----------------

func (h *Handler) ListSDWANInventoryDevices(c *gin.Context) {
	var q service.SDWANInventoryQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, errs.InvalidErr(err))
		return
	}
	rows, total, err := h.Svc.ListSDWANInventoryDevices(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	page, pageSize := q.Page, q.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	response.Page(c, rows, total, page, pageSize)
}

func (h *Handler) GetSDWANInventoryDevice(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	row, err := h.Svc.GetSDWANInventoryDevice(c.Request.Context(), id, "", principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

func (h *Handler) CreateSDWANInventoryDevice(c *gin.Context) {
	var req service.SDWANInventoryDeviceReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANInventoryDevice(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

func (h *Handler) UpdateSDWANInventoryDevice(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANInventoryDeviceReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.UpdateSDWANInventoryDevice(c.Request.Context(), id, &req, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

func (h *Handler) DeleteSDWANInventoryDevice(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANInventoryDevice(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

func (h *Handler) ChangeSDWANInventoryStatus(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANInventoryActionReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.ChangeSDWANInventoryStatus(c.Request.Context(), id, &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

func (h *Handler) ListSDWANStockMovements(c *gin.Context) {
	var q service.SDWANInventoryQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		response.Fail(c, errs.InvalidErr(err))
		return
	}
	rows, total, err := h.Svc.ListSDWANStockMovements(c.Request.Context(), &q, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	page, pageSize := q.Page, q.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	response.Page(c, rows, total, page, pageSize)
}

// ---------------- 项目档案 ----------------

// ListSDWANProjects 项目列表（支持 keyword/status/enabled，含设备统计）。
func (h *Handler) ListSDWANProjects(c *gin.Context) {
	var status *int
	if v := strings.TrimSpace(c.Query("status")); v != "" && v != "all" {
		if n, err := strconv.Atoi(v); err == nil {
			status = &n
		}
	}
	onlyEnabled := c.Query("enabled") == "true"
	rows, err := h.Svc.ListSDWANProjects(c.Request.Context(), principal.Must(c), c.Query("keyword"), status, onlyEnabled)
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, rows)
}

func (h *Handler) CreateSDWANProject(c *gin.Context) {
	var req service.SDWANProjectReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANProject(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

func (h *Handler) UpdateSDWANProject(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.SDWANProjectReq
	if !bindJSON(c, &req) {
		return
	}
	if err := h.Svc.UpdateSDWANProject(c.Request.Context(), id, &req, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}

func (h *Handler) DeleteSDWANProject(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	if err := h.Svc.DeleteSDWANProject(c.Request.Context(), id, principal.Must(c)); err != nil {
		response.Fail(c, err)
		return
	}
	response.Ok(c)
}
