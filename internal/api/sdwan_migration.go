package api

import (
	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// ListSDWANMigrations 实例迁移任务列表（指标 48）。
func (h *Handler) ListSDWANMigrations(c *gin.Context) {
	list, err := h.Svc.ListSDWANMigrations(c.Request.Context(), queryID(c, "networkId"), principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, list)
}

// CreateSDWANMigration 创建迁移任务。
func (h *Handler) CreateSDWANMigration(c *gin.Context) {
	var req service.SDWANMigrationReq
	if !bindJSON(c, &req) {
		return
	}
	row, err := h.Svc.CreateSDWANMigration(c.Request.Context(), &req, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// VerifySDWANMigration 校验接管结果（目标节点回执配置）。
func (h *Handler) VerifySDWANMigration(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	row, err := h.Svc.VerifySDWANMigration(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}

// RollbackSDWANMigration 回切迁移。
func (h *Handler) RollbackSDWANMigration(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	row, err := h.Svc.RollbackSDWANMigration(c.Request.Context(), id, principal.Must(c))
	if err != nil {
		response.Fail(c, err)
		return
	}
	response.OkData(c, row)
}
