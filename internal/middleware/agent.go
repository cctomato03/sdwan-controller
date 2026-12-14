package middleware

import (
	"errors"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// NodeAuth 校验 Agent 长期令牌（Authorization: Bearer 或 X-Agent-Token）。
//
// 与用户 Auth 中间件完全独立：只接受 sdwan_node_token，成功后注入
// principal.AgentInfo，绝不会把 Agent 请求当作管理员主体。
//
// 令牌层面的失败（缺失/不存在/已撤销/已过期/跨租户）统一返回
// 401 + ErrAgentTokenInvalid，不区分原因以避免枚举。持有正确令牌的调用方
// 额外获知节点状态：blocked 返回 ErrNodeBlocked（70103），revoked 返回
// ErrEnrollStageInvalid（70106），让 Agent 能停止数据面而不是继续转发流量。
func NodeAuth(svc *service.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		plain := extractAgentToken(c)
		if plain == "" {
			unauthorized(c, errs.ErrAgentTokenInvalid)
			return
		}

		info, err := svc.AuthenticateAgentToken(c.Request.Context(), plain)
		if err != nil {
			var appErr *errs.AppError
			if errors.As(err, &appErr) && appErr.Code == errs.ErrAgentTokenInvalid.Code {
				unauthorized(c, errs.ErrAgentTokenInvalid)
				return
			}
			response.Fail(c, err)
			c.Abort()
			return
		}

		principal.SetAgent(c, info)
		c.Next()
	}
}

// extractAgentToken 提取 Agent 令牌。
//
// 只接受请求头，不支持查询参数，避免令牌出现在网关/访问日志里。
func extractAgentToken(c *gin.Context) string {
	if auth := c.GetHeader("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return strings.TrimSpace(c.GetHeader("X-Agent-Token"))
}
