// Package router 路由注册：全局中间件 + 模块分组 + 权限码声明。
package router

import (
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/api"
	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/metrics"
	"github.com/cctomato03/sdwan-controller/internal/middleware"
	"github.com/cctomato03/sdwan-controller/internal/openapi"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/internal/webui"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/response"
)

// New 构建 Gin 引擎。
func New(cfg *config.Config, svc *service.Service, h *api.Handler) *gin.Engine {
	if cfg.App.Mode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(
		middleware.Trace(),
		middleware.Recovery(),
		middleware.SecurityHeaders(),
		middleware.CORS(cfg.App.CorsOrigins),
		middleware.Metrics(),
	)

	// 健康检查（免认证，供探针使用）
	health := &middleware.Health{Svc: svc, Boot: time.Now()}
	health.Register(r)

	// 在线接口文档：/swagger/index.html（页面） + /swagger/openapi.json（规范）
	if cfg.Swagger.Enabled {
		index, spec := openapi.Handler(r.Routes, openapi.Info{
			Title:       cfg.Swagger.Title,
			Description: cfg.Swagger.Desc,
			Version:     middleware.BuildVersion(),
			BasePath:    "/api/v1",
		})
		r.GET("/swagger", func(c *gin.Context) { c.Redirect(http.StatusFound, "/swagger/index.html") })
		r.GET("/swagger/index.html", index)
		r.GET("/swagger/openapi.json", spec)
	}

	// Prometheus 指标（默认开启；配置 token 后需带 X-Metrics-Token 头或 ?token=）
	if cfg.Metrics.Enabled {
		r.GET("/metrics", metricsHandler(svc, cfg))
	}

	// 本地存储文件直出（OSS 模式由 bucket 域名/CDN 提供，不需此路由）
	if cfg.Storage.Type == "local" {
		dir := cfg.Storage.Local.BaseDir
		prefix := cfg.Storage.Local.URLPrefix
		if prefix == "" {
			prefix = "/static"
		}
		if err := os.MkdirAll(dir, 0o755); err == nil {
			r.Static(prefix, dir)
		}
	}

	if cfg.SDWAN.Enabled {
		// 对等体入站推送（凭 X-Sdwan-Sync-Token 认证，handler 内校验）；
		// 放在 pub 组外，避免限流影响大快照推送（同步令牌本身就是认证）。
		r.POST("/api/v1/internal/controller-sync/push", h.PushSDWANControllerSync)
	}

	v1 := r.Group("/api/v1")

	// ---------- 公开接口（限流保护） ----------
	pub := v1.Group("", middleware.RateLimit(svc, 30, time.Minute))
	{
		pub.GET("/auth/captcha", h.Captcha)
		pub.POST("/auth/login", h.Login)
		pub.POST("/auth/refresh", h.Refresh)
		pub.GET("/system/configs/public", h.PublicConfig)
		pub.GET("/public/site-config", h.GetSiteConfig)
		pub.GET("/public/password-policy", h.PasswordPolicy) // 密码规则：注册/改密前展示，避免用户盲试 // 站点配置：登录页渲染前就要拿到（名称/logo/背景/注册开关）
		if cfg.SDWAN.Enabled {
			// Agent 零接触入网：凭入网令牌识别租户，无登录主体，单独限流。
			pub.POST("/public/sdwan/enroll", middleware.RateLimit(svc, 10, time.Minute), h.SubmitSDWANEnrollment)
			pub.POST("/public/sdwan/enroll/status", middleware.RateLimit(svc, 10, time.Minute), h.SDWANEnrollStatus)
			pub.POST("/public/sdwan/enroll/claim", middleware.RateLimit(svc, 10, time.Minute), h.ClaimSDWANEnrollment)

			// Agent 长期接口：只认 sdwan_node_token，与用户登录态完全隔离。
			agent := v1.Group("/agent",
				middleware.RateLimit(svc, 120, time.Minute),
				middleware.NodeAuth(svc),
			)
			agent.POST("/heartbeat", h.HeartbeatSDWANAgent)
			agent.POST("/config", h.PullSDWANAgentConfig)
			agent.POST("/config/ack", h.AckSDWANAgentConfig)
			agent.POST("/credentials/refresh", h.RefreshSDWANAgentCredentials)
			// 会话生命周期：节点只能为自己创建/续期会话。
			agent.POST("/sessions", h.CreateSDWANSession)
			agent.POST("/sessions/renew", h.RenewSDWANSession)
			// 数据记录上报：内容哈希防篡改。
			agent.POST("/data-records", h.AppendSDWANDataRecord)
			// 批量上报：单请求内全有或全无，条数与总载荷上限由服务层约束。
			agent.POST("/data-records/batch", h.AppendSDWANDataRecords)
		}
	}

	// ---------- 需登录接口 ----------
	authed := v1.Group("", middleware.Auth(svc), middleware.OperLog(svc))
	{
		authed.POST("/auth/logout", h.Logout)
		authed.GET("/auth/userinfo", h.UserInfo)
		authed.GET("/auth/routes", h.UserRoutes) // 前端动态路由表（Web Admin Pro 后端权限模式）
		authed.GET("/dicts/:code", h.DictData)   // 字典为高频只读接口，登录即可读

		// 站点个性化配置
		authed.GET("/system/site-config", middleware.Perm("system:site:list"), h.GetSiteConfig)
		authed.PUT("/system/site-config", middleware.Perm("system:site:update"), h.UpdateSiteConfig)

		authed.GET("/profile", h.MyProfile)
		authed.PUT("/profile", h.UpdateMyProfile)
		authed.PUT("/profile/password", h.ChangePassword)

		// 工作中心（每个用户都有：待办 / 消息 / 通知）
		my := authed.Group("/my")
		my.GET("/summary", h.MyWorkbenchSummary)
		my.GET("/todos", h.ListMyTodos)
		my.GET("/todos/summary", h.MyTodoSummary)
		my.POST("/todos", h.CreateMyTodo)
		my.PUT("/todos/:id/status", h.UpdateMyTodoStatus)
		my.DELETE("/todos/:id", h.DeleteMyTodo)
		my.GET("/notices", h.ListMyNotices)
		my.POST("/notices/:id/read", h.MarkNoticeRead)

		// 用户
		u := authed.Group("/system/users")
		u.GET("", middleware.Perm("system:user:list"), h.ListUsers)
		u.GET("/:id", middleware.Perm("system:user:list"), h.GetUser)
		u.POST("", middleware.Perm("system:user:create"), h.CreateUser)
		u.PUT("/:id", middleware.Perm("system:user:update"), h.UpdateUser)
		u.DELETE("", middleware.Perm("system:user:delete"), h.DeleteUsers)
		u.PUT("/:id/status", middleware.Perm("system:user:update"), h.ChangeUserStatus)
		u.PUT("/:id/reset-password", middleware.Perm("system:user:reset-pwd"), h.ResetUserPassword)
		u.PUT("/:id/roles", middleware.Perm("system:user:assign"), h.AssignUserRoles)

		// 角色
		ro := authed.Group("/system/roles")
		ro.GET("", middleware.Perm("system:role:list"), h.ListRoles)
		ro.GET("/all", middleware.Perm("system:role:list"), h.AllRoles)
		ro.POST("", middleware.Perm("system:role:create"), h.CreateRole)
		ro.PUT("/:id", middleware.Perm("system:role:update"), h.UpdateRole)
		ro.DELETE("/:id", middleware.Perm("system:role:delete"), h.DeleteRole)
		ro.GET("/:id/granted", middleware.Perm("system:role:list"), h.RoleGranted)
		ro.PUT("/:id/grant", middleware.Perm("system:role:grant"), h.GrantRole)

		// 菜单
		m := authed.Group("/system/menus")
		m.GET("/tree", middleware.Perm("system:menu:list"), h.MenuTree)
		m.POST("", middleware.Perm("system:menu:create"), h.CreateMenu)
		m.PUT("/:id", middleware.Perm("system:menu:update"), h.UpdateMenu)
		m.DELETE("/:id", middleware.Perm("system:menu:delete"), h.DeleteMenu)

		// 部门
		d := authed.Group("/system/depts")
		d.GET("/tree", middleware.Perm("system:dept:list"), h.DeptTree)
		d.GET("/detail/:id", middleware.Perm("system:dept:list"), h.DeptDetail)
		d.POST("", middleware.Perm("system:dept:create"), h.CreateDept)
		d.PUT("/:id", middleware.Perm("system:dept:update"), h.UpdateDept)
		d.DELETE("/:id", middleware.Perm("system:dept:delete"), h.DeleteDept)

		// 岗位
		p := authed.Group("/system/posts")
		p.GET("", middleware.Perm("system:post:list"), h.ListPosts)
		p.POST("", middleware.Perm("system:post:create"), h.CreatePost)
		p.PUT("/:id", middleware.Perm("system:post:update"), h.UpdatePost)
		p.DELETE("/:id", middleware.Perm("system:post:delete"), h.DeletePost)

		// 字典
		dd := authed.Group("/system/dict")
		dd.GET("/types", middleware.Perm("system:dict:list"), h.ListDictTypes)
		dd.POST("/types", middleware.Perm("system:dict:create"), h.CreateDictType)
		dd.PUT("/types/:id", middleware.Perm("system:dict:update"), h.UpdateDictType)
		dd.DELETE("/types/:id", middleware.Perm("system:dict:delete"), h.DeleteDictType)
		dd.POST("/data", middleware.Perm("system:dict:create"), h.CreateDictData)
		dd.PUT("/data/:id", middleware.Perm("system:dict:update"), h.UpdateDictData)
		dd.DELETE("/data/:id", middleware.Perm("system:dict:delete"), h.DeleteDictData)

		// 参数
		cf := authed.Group("/system/configs")
		cf.GET("", middleware.Perm("system:config:list"), h.ListConfigs)
		cf.POST("", middleware.Perm("system:config:create"), h.CreateConfig)
		cf.PUT("/:id", middleware.Perm("system:config:update"), h.UpdateConfig)
		cf.DELETE("/:id", middleware.Perm("system:config:delete"), h.DeleteConfig)

		// 租户
		tn := authed.Group("/system/tenants")
		tn.GET("", middleware.Perm("system:tenant:list"), h.ListTenants)
		tn.POST("", middleware.Perm("system:tenant:create"), h.CreateTenant)
		tn.PUT("/:id", middleware.Perm("system:tenant:update"), h.UpdateTenant)
		tn.DELETE("/:id", middleware.Perm("system:tenant:delete"), h.DeleteTenant)

		// 代码生成器
		gen := authed.Group("/tool/gen")
		gen.GET("/tables", middleware.Perm("tool:gen:list"), h.GenTables)
		gen.GET("/tables/:table", middleware.Perm("tool:gen:list"), h.GenTableDetail)
		gen.GET("/tables/:table/preview", middleware.Perm("tool:gen:preview"), h.GenPreview)
		gen.POST("/download", middleware.Perm("tool:gen:download"), h.GenDownload)

		// Excel 导出 / 导入
		u.GET("/export", middleware.Perm("system:user:export"), h.ExportUsers)
		u.GET("/import-template", middleware.Perm("system:user:import"), h.UserImportTemplate)
		u.POST("/import", middleware.Perm("system:user:import"), h.ImportUsers)

		// 通知公告
		nt := authed.Group("/system/notices")
		nt.GET("", middleware.Perm("system:notice:list"), h.ListNotices)
		nt.GET("/:id", middleware.Perm("system:notice:list"), h.GetNotice)
		nt.POST("", middleware.Perm("system:notice:create"), h.CreateNotice)
		nt.PUT("/:id", middleware.Perm("system:notice:update"), h.UpdateNotice)
		nt.DELETE("/:id", middleware.Perm("system:notice:delete"), h.DeleteNotice)
		nt.POST("/:id/publish", middleware.Perm("system:notice:publish"), h.PublishNotice)

		// 站内信（当前登录用户自己的，登录即可用，无需额外权限码）
		// 消息与待办推送（后台手工发起；开放接口见下方 open 分组）
		push := authed.Group("/system/push")
		push.POST("/messages", middleware.Perm("system:push:create"), h.PushMessage)
		push.POST("/todos", middleware.Perm("system:push:create"), h.PushTodo)

		msg := authed.Group("/messages")
		msg.GET("", h.ListMyMessages)
		msg.GET("/unread-count", h.UnreadMessageCount)
		msg.PUT("/:id/read", h.MarkMessageRead)
		msg.PUT("/read-all", h.MarkAllMessagesRead)
		msg.DELETE("/:id", h.DeleteMyMessage)

		// 文件
		f := authed.Group("/files")
		f.POST("/upload", middleware.Perm("system:file:upload"), h.UploadFile)
		// OSS 直传：签名 + 回执（存储为本地磁盘时签名接口会返回「不支持」，前端自动回退到 /files/upload）
		f.POST("/oss-ticket", middleware.Perm("system:file:upload"), h.OSSUploadTicket)
		f.POST("/oss-record", middleware.Perm("system:file:upload"), h.OSSUploadRecord)
		f.GET("", middleware.Perm("system:file:list"), h.ListFiles)
		f.DELETE("/:id", middleware.Perm("system:file:delete"), h.DeleteFile)
		f.GET("/:id/url", h.FileURL)

		// 监控
		mon := authed.Group("/monitor")
		mon.GET("/login-logs", middleware.Perm("monitor:login-log:list"), h.ListLoginLogs)
		mon.GET("/oper-logs", middleware.Perm("monitor:oper-log:list"), h.ListOperLogs)
		mon.GET("/oper-logs/export", middleware.Perm("monitor:oper-log:export"), h.ExportOperLogs)
		mon.GET("/online", middleware.Perm("monitor:online:list"), h.OnlineUsers)
		mon.DELETE("/online", middleware.Perm("monitor:online:list"), h.KickUser)
		mon.GET("/server", middleware.Perm("monitor:server:view"), h.ServerInfo)

		// 首页概览
		authed.GET("/dashboard/summary", h.DashboardSummary)

		// 定时任务
		j := authed.Group("/system/jobs")
		j.GET("", middleware.Perm("system:job:list"), h.ListJobs)
		j.GET("/meta", middleware.Perm("system:job:list"), h.JobMeta)
		j.POST("", middleware.Perm("system:job:create"), h.CreateJob)
		j.PUT("/:id", middleware.Perm("system:job:update"), h.UpdateJob)
		j.PUT("/:id/status", middleware.Perm("system:job:update"), h.SetJobStatus)
		j.POST("/:id/run", middleware.Perm("system:job:run"), h.RunJob)
		j.DELETE("/:id", middleware.Perm("system:job:delete"), h.DeleteJob)
		j.GET("/logs", middleware.Perm("system:job:list"), h.ListJobLogs)

		// SDWAN 控制面（开关关闭时不注册任何路由）
		if cfg.SDWAN.Enabled {
			s := authed.Group("/sdwan")

			// 虚拟网络
			s.GET("/networks", middleware.Perm("sdwan:network:list"), h.ListSDWANNetworks)
			s.POST("/networks", middleware.Perm("sdwan:network:create"), h.CreateSDWANNetwork)
			s.GET("/networks/:id", middleware.Perm("sdwan:network:query"), h.GetSDWANNetwork)
			s.PUT("/networks/:id", middleware.Perm("sdwan:network:update"), h.UpdateSDWANNetwork)
			s.DELETE("/networks/:id", middleware.Perm("sdwan:network:delete"), h.DeleteSDWANNetwork)
			s.GET("/networks/:id/subnets", middleware.Perm("sdwan:subnet:list"), h.ListSDWANSubnets)
			s.POST("/networks/:id/subnets", middleware.Perm("sdwan:subnet:create"), h.CreateSDWANSubnet)
			s.PUT("/networks/:id/subnets/:subnetId", middleware.Perm("sdwan:subnet:update"), h.UpdateSDWANSubnet)
			s.DELETE("/networks/:id/subnets/:subnetId", middleware.Perm("sdwan:subnet:delete"), h.DeleteSDWANSubnet)
			// 出口地址映射（指标 21）：目标网段 → 出口节点 VIP，编译进 unsafe_routes
			s.GET("/networks/:id/egress", middleware.Perm("sdwan:network:query"), h.ListSDWANEgressRoutes)
			s.POST("/networks/:id/egress", middleware.Perm("sdwan:network:update"), h.CreateSDWANEgressRoute)
			s.DELETE("/networks/:id/egress", middleware.Perm("sdwan:network:update"), h.DeleteSDWANEgressRoute)

			// 节点
			s.GET("/nodes", middleware.Perm("sdwan:node:list"), h.ListSDWANNodes)
			s.POST("/nodes", middleware.Perm("sdwan:node:create"), h.CreateSDWANNode)
			s.GET("/nodes/:id", middleware.Perm("sdwan:node:query"), h.GetSDWANNode)
			s.PUT("/nodes/:id", middleware.Perm("sdwan:node:update"), h.UpdateSDWANNode)
			s.DELETE("/nodes/:id", middleware.Perm("sdwan:node:delete"), h.DeleteSDWANNode)
			// 审批同时要求节点审批与证书签发权限，避免仅有审批权即可签发证书。
			s.POST("/nodes/:id/approve", middleware.Perm("sdwan:node:approve"), middleware.Perm("sdwan:cert:issue"), h.ApproveSDWANNode)
			s.POST("/nodes/:id/block", middleware.Perm("sdwan:node:block"), h.BlockSDWANNode)
			s.POST("/nodes/:id/renew", middleware.Perm("sdwan:cert:renew"), h.RenewSDWANNodeCert)
			s.POST("/nodes/:id/networks/:networkId/role", middleware.Perm("sdwan:node:update"), h.SetSDWANNodeNetworkRole)
			s.POST("/nodes/:id/networks/:networkId/relay", middleware.Perm("sdwan:node:update"), h.SetSDWANNodeForcedRelay)
			s.POST("/nodes/:id/revoke", middleware.Perm("sdwan:cert:revoke"), h.RevokeSDWANNode)
			// Agent 令牌轮换与重新领取：均视为节点更新操作。
			s.POST("/nodes/:id/agent-token", middleware.Perm("sdwan:node:update"), h.RotateSDWANNodeAgentToken)
			s.POST("/nodes/:id/claim-rearm", middleware.Perm("sdwan:node:update"), h.RearmSDWANNodeClaim)

			// 入网令牌（独立权限点，避免「能看节点」即能签入网令牌）
			s.GET("/enrollment/tokens", middleware.Perm("sdwan:token:list"), h.ListSDWANEnrollmentTokens)
			s.POST("/enrollment/tokens", middleware.Perm("sdwan:token:create"), h.CreateSDWANEnrollmentToken)
			s.DELETE("/enrollment/tokens/:id", middleware.Perm("sdwan:token:delete"), h.RevokeSDWANEnrollmentToken)

			// 证书
			s.GET("/certs", middleware.Perm("sdwan:cert:list"), h.ListSDWANCerts)

			// 设备仓储（库存/型号/仓库/流水）
			s.GET("/inventory/models", middleware.Perm("sdwan:model:list"), h.ListSDWANDeviceModels)
			s.POST("/inventory/models", middleware.Perm("sdwan:model:create"), h.CreateSDWANDeviceModel)
			s.PUT("/inventory/models/:id", middleware.Perm("sdwan:model:update"), h.UpdateSDWANDeviceModel)
			s.DELETE("/inventory/models/:id", middleware.Perm("sdwan:model:delete"), h.DeleteSDWANDeviceModel)
			// 项目档案：设备出库/预留时归属项目
			s.GET("/projects", middleware.Perm("sdwan:project:list"), h.ListSDWANProjects)
			s.POST("/projects", middleware.Perm("sdwan:project:create"), h.CreateSDWANProject)
			s.PUT("/projects/:id", middleware.Perm("sdwan:project:update"), h.UpdateSDWANProject)
			s.DELETE("/projects/:id", middleware.Perm("sdwan:project:delete"), h.DeleteSDWANProject)
			// 流量采集：按虚拟网络维度创建采集任务并留存流量记录
			s.GET("/traffic/tasks", middleware.Perm("sdwan:traffic:list"), h.ListSDWANTrafficTasks)
			s.POST("/traffic/tasks", middleware.Perm("sdwan:traffic:create"), h.CreateSDWANTrafficTask)
			s.PUT("/traffic/tasks/:id", middleware.Perm("sdwan:traffic:update"), h.UpdateSDWANTrafficTask)
			s.PUT("/traffic/tasks/:id/status", middleware.Perm("sdwan:traffic:update"), h.SetSDWANTrafficTaskStatus)
			s.DELETE("/traffic/tasks/:id", middleware.Perm("sdwan:traffic:delete"), h.DeleteSDWANTrafficTask)
			s.GET("/traffic/records", middleware.Perm("sdwan:traffic:list"), h.ListSDWANTrafficRecords)
			s.POST("/traffic/records", middleware.Perm("sdwan:traffic:ingest"), h.IngestSDWANTrafficRecords)

			s.GET("/inventory/warehouses", middleware.Perm("sdwan:warehouse:list"), h.ListSDWANWarehouses)
			s.POST("/inventory/warehouses", middleware.Perm("sdwan:warehouse:create"), h.CreateSDWANWarehouse)
			s.PUT("/inventory/warehouses/:id", middleware.Perm("sdwan:warehouse:update"), h.UpdateSDWANWarehouse)
			s.DELETE("/inventory/warehouses/:id", middleware.Perm("sdwan:warehouse:delete"), h.DeleteSDWANWarehouse)
			s.GET("/inventory/devices", middleware.Perm("sdwan:inventory:list"), h.ListSDWANInventoryDevices)
			s.POST("/inventory/devices", middleware.Perm("sdwan:inventory:create"), h.CreateSDWANInventoryDevice)
			s.GET("/inventory/devices/:id", middleware.Perm("sdwan:inventory:list"), h.GetSDWANInventoryDevice)
			s.PUT("/inventory/devices/:id", middleware.Perm("sdwan:inventory:update"), h.UpdateSDWANInventoryDevice)
			s.DELETE("/inventory/devices/:id", middleware.Perm("sdwan:inventory:delete"), h.DeleteSDWANInventoryDevice)
			s.POST("/inventory/devices/:id/action", middleware.Perm("sdwan:inventory:update"), h.ChangeSDWANInventoryStatus)
			s.GET("/inventory/movements", middleware.Perm("sdwan:inventory:list"), h.ListSDWANStockMovements)

			// 配置编译 / 下发 / 回执
			s.GET("/config/deliveries", middleware.Perm("sdwan:config:list"), h.ListSDWANConfigDeliveries)
			s.POST("/config/compile", middleware.Perm("sdwan:config:compile"), h.CompileSDWANNodeConfig)
			s.POST("/config/deliveries/:id/deliver", middleware.Perm("sdwan:config:deliver"), h.DeliverSDWANConfig)
			s.POST("/config/deliveries/:id/ack", middleware.Perm("sdwan:config:ack"), h.AckSDWANConfigDelivery)

			// 安全域
			s.GET("/security-domains", middleware.Perm("sdwan:policy:list"), h.ListSDWANSecurityDomains)
			s.POST("/security-domains", middleware.Perm("sdwan:policy:create"), h.CreateSDWANSecurityDomain)
			s.GET("/security-domains/:id", middleware.Perm("sdwan:policy:list"), h.GetSDWANSecurityDomain)
			s.PUT("/security-domains/:id", middleware.Perm("sdwan:policy:update"), h.UpdateSDWANSecurityDomain)
			s.DELETE("/security-domains/:id", middleware.Perm("sdwan:policy:delete"), h.DeleteSDWANSecurityDomain)

			// 访问策略
			s.GET("/policies", middleware.Perm("sdwan:policy:list"), h.ListSDWANPolicies)
			s.POST("/policies", middleware.Perm("sdwan:policy:create"), h.CreateSDWANPolicy)
			s.GET("/policies/:id", middleware.Perm("sdwan:policy:list"), h.GetSDWANPolicy)
			s.PUT("/policies/:id", middleware.Perm("sdwan:policy:update"), h.UpdateSDWANPolicy)
			s.DELETE("/policies/:id", middleware.Perm("sdwan:policy:delete"), h.DeleteSDWANPolicy)

			// 临时授权
			s.GET("/temp-grants", middleware.Perm("sdwan:policy:list"), h.ListSDWANTempGrants)
			s.POST("/temp-grants", middleware.Perm("sdwan:policy:create"), h.CreateSDWANTempGrant)
			s.GET("/temp-grants/:id", middleware.Perm("sdwan:policy:list"), h.GetSDWANTempGrant)
			s.POST("/temp-grants/:id/revoke", middleware.Perm("sdwan:policy:update"), h.RevokeSDWANTempGrant)

			// 逃生授权
			s.GET("/escape-grants", middleware.Perm("sdwan:policy:list"), h.ListSDWANEscapeGrants)
			s.POST("/escape-grants", middleware.Perm("sdwan:policy:create"), h.CreateSDWANEscapeGrant)
			s.POST("/escape-grants/:id/revoke", middleware.Perm("sdwan:policy:update"), h.RevokeSDWANEscapeGrant)

			// 过期授权回收
			s.POST("/grants/reclaim", middleware.Perm("sdwan:policy:update"), h.ReclaimSDWANExpiredGrants)

			// 会话生命周期
			s.GET("/sessions", middleware.Perm("sdwan:session:list"), h.ListSDWANSessions)
			s.GET("/sessions/:id", middleware.Perm("sdwan:session:list"), h.GetSDWANSession)
			s.POST("/sessions/:id/kick", middleware.Perm("sdwan:session:kick"), h.KickSDWANSession)
			s.GET("/sessions/:id/trace", middleware.Perm("sdwan:session:trace"), h.TraceSDWANSession)
			s.POST("/sessions/reclaim", middleware.Perm("sdwan:session:kick"), h.ReclaimSDWANSessions)

			// 链式哈希审计
			s.GET("/audit/traces", middleware.Perm("sdwan:audit:list"), h.ListSDWANTraces)
			s.POST("/audit/verify", middleware.Perm("sdwan:audit:verify"), h.VerifySDWANTraceChain)
			s.GET("/audit/data-records", middleware.Perm("sdwan:audit:list"), h.ListSDWANDataRecords)

			// 多级控制器：区域（region）与控制器对等体（controller peer）
			s.GET("/regions", middleware.Perm("sdwan:ha:list"), h.ListSDWANRegions)
			s.POST("/regions", middleware.Perm("sdwan:ha:update"), h.CreateSDWANRegion)
			s.GET("/regions/:id", middleware.Perm("sdwan:ha:list"), h.GetSDWANRegion)
			s.PUT("/regions/:id", middleware.Perm("sdwan:ha:update"), h.UpdateSDWANRegion)
			s.DELETE("/regions/:id", middleware.Perm("sdwan:ha:update"), h.DeleteSDWANRegion)

			s.GET("/controller-peers", middleware.Perm("sdwan:ha:list"), h.ListSDWANControllerPeers)
			s.POST("/controller-peers", middleware.Perm("sdwan:ha:update"), h.CreateSDWANControllerPeer)
			s.GET("/controller-peers/:id", middleware.Perm("sdwan:ha:list"), h.GetSDWANControllerPeer)
			s.PUT("/controller-peers/:id", middleware.Perm("sdwan:ha:update"), h.UpdateSDWANControllerPeer)
			s.DELETE("/controller-peers/:id", middleware.Perm("sdwan:ha:update"), h.DeleteSDWANControllerPeer)
			s.POST("/controller-peers/:id/sync", middleware.Perm("sdwan:ha:update"), h.RecordSDWANControllerPeerSync)
			// 管理员手动触发一轮出站同步（幂等，用于运维排查）。
			s.POST("/controller-peers/sync/run", middleware.Perm("sdwan:ha:update"), h.TriggerSDWANControllerSync)

			// 多级控制器：区域领导租约（HA 管理端）
			// 实例业务迁移（指标 48）
			s.GET("/migrations", middleware.Perm("sdwan:ha:list"), h.ListSDWANMigrations)
			s.POST("/migrations", middleware.Perm("sdwan:ha:update"), h.CreateSDWANMigration)
			s.POST("/migrations/:id/verify", middleware.Perm("sdwan:ha:update"), h.VerifySDWANMigration)
			s.POST("/migrations/:id/rollback", middleware.Perm("sdwan:ha:update"), h.RollbackSDWANMigration)

			s.GET("/ha/leases", middleware.Perm("sdwan:ha:list"), h.ListSDWANHALeases)
			s.GET("/ha/leases/:id", middleware.Perm("sdwan:ha:list"), h.GetSDWANHALease)
			s.POST("/ha/leases/:id/release", middleware.Perm("sdwan:ha:update"), h.ReleaseSDWANHALease)
		}
	}

	// ---------- 开放接口（业务系统对接：X-API-KEY，未配置时整体 404） ----------
	open := v1.Group("/open", middleware.APIKey(svc))
	{
		open.POST("/messages", h.OpenPushMessage)
		open.POST("/todos", h.OpenPushTodo)
	}

	// 未知 API 统一 404
	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api") {
			response.Fail(c, errs.ErrNotFound)
			return
		}
		serveSPA(c)
	})

	return r
}

// metricsHandler 输出 Prometheus 文本格式指标（含 MySQL / Redis 探针）。
func metricsHandler(svc *service.Service, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if cfg.Metrics.Token != "" {
			token := c.GetHeader("X-Metrics-Token")
			if token == "" {
				token = c.Query("token")
			}
			if token != cfg.Metrics.Token {
				c.String(http.StatusUnauthorized, "metrics token required")
				return
			}
		}
		ctx := c.Request.Context()
		extras := metrics.Extras{
			Build: map[string]string{
				"version":   middleware.BuildVersion(),
				"commit":    middleware.BuildCommit(),
				"buildTime": middleware.BuildTime(),
			},
			MySQL: map[string]float64{},
		}
		if sqlDB, err := svc.Repo.DB.DB(); err == nil {
			st := sqlDB.Stats()
			extras.MySQL["open"] = float64(st.OpenConnections)
			extras.MySQL["in_use"] = float64(st.InUse)
			extras.MySQL["idle"] = float64(st.Idle)
		}
		if svc.Cache.Ping(ctx) == nil {
			extras.Redis = 1
		}
		c.Header("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		metrics.Default.Render(c.Writer, extras)
	}
}

// serveSPA 托管前端产物并支持 history 路由回退（前后端分离时此段不会命中）。
func serveSPA(c *gin.Context) {
	static, err := webui.Dist()
	if err != nil {
		c.String(http.StatusNotFound, "前端产物未就绪：请构建 web/dist 或使用前后端分离部署")
		return
	}
	p := strings.TrimPrefix(c.Request.URL.Path, "/")
	if p != "" {
		if f, err := static.Open(p); err == nil {
			defer f.Close()
			http.FileServer(http.FS(static)).ServeHTTP(c.Writer, c.Request)
			return
		}
	}
	index, err := fs.ReadFile(static, "index.html")
	if err != nil {
		c.String(http.StatusNotFound, "index.html 不存在")
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", index)
}
