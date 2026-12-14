package api_test

// 本文件以外部测试包（api_test）方式验证 SDWAN HTTP 层：
// 路由注册开关、鉴权/权限拦截、列表处理器与公开入网接口。
//
// 采用外部包的原因：路由包 router 依赖 api，若用 package api 编写测试并导入
// router，会形成测试导入环（api -> router -> api）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/api"
	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/middleware"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/repository"
	"github.com/cctomato03/sdwan-controller/internal/router"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/ipam"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/cache"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// newAPITestService 构建接入 SQLite 的测试服务，供路由与处理器测试复用。
func newAPITestService(t *testing.T, sdwanEnabled bool) (*service.Service, *gorm.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sdwan-api.db")
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(
		&entity.SDWANNetwork{},
		&entity.SDWANSubnet{},
		&entity.SDWANIPAllocation{},
		&entity.SDWANNode{},
		&entity.SDWANNodeToken{},
		&entity.SDWANNodeNetwork{},
		&entity.SDWANCA{},
		&entity.SDWANCert{},
		&entity.SDWANConfigDelivery{},
		&entity.SDWANRoute{},
		&entity.SDWANSession{},
		&entity.SDWANTrace{},
		&entity.SDWANDataRecord{},
		&entity.SDWANRegion{},
		&entity.SDWANControllerPeer{},
		&entity.SDWANHALease{},
	); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	keyring, err := pki.NewKeyring("test-pki-secret")
	if err != nil {
		t.Fatalf("初始化测试密钥环失败: %v", err)
	}
	cfg := &config.Config{
		SDWAN: config.SDWAN{Enabled: sdwanEnabled, PKISecret: "test-pki-secret"},
		JWT:   config.JWT{Secret: "test-jwt-secret"},
	}
	svc := &service.Service{
		Repo:       &repository.Repo{DB: db, Cfg: cfg},
		Cache:      cache.New(nil, ""),
		Cfg:        cfg,
		PKIKeyring: keyring,
		IPAM:       ipam.New(db),
	}
	return svc, db
}

// routeSet 收集引擎已注册路由，键为 "METHOD PATH"。
func routeSet(engine *gin.Engine) map[string]bool {
	set := make(map[string]bool, len(engine.Routes()))
	for _, r := range engine.Routes() {
		set[r.Method+" "+r.Path] = true
	}
	return set
}

// TestSDWANRouteTable 验证开关开启时 SDWAN 路由全部注册。
func TestSDWANRouteTable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, _ := newAPITestService(t, true)
	engine := router.New(svc.Cfg, svc, api.New(svc))
	set := routeSet(engine)

	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/sdwan/networks"},
		{http.MethodPost, "/api/v1/sdwan/networks"},
		{http.MethodGet, "/api/v1/sdwan/networks/:id"},
		{http.MethodPut, "/api/v1/sdwan/networks/:id"},
		{http.MethodDelete, "/api/v1/sdwan/networks/:id"},
		{http.MethodGet, "/api/v1/sdwan/networks/:id/subnets"},
		{http.MethodPost, "/api/v1/sdwan/networks/:id/subnets"},
		{http.MethodPut, "/api/v1/sdwan/networks/:id/subnets/:subnetId"},
		{http.MethodDelete, "/api/v1/sdwan/networks/:id/subnets/:subnetId"},
		{http.MethodGet, "/api/v1/sdwan/nodes"},
		{http.MethodPost, "/api/v1/sdwan/nodes"},
		{http.MethodGet, "/api/v1/sdwan/nodes/:id"},
		{http.MethodPut, "/api/v1/sdwan/nodes/:id"},
		{http.MethodDelete, "/api/v1/sdwan/nodes/:id"},
		{http.MethodPost, "/api/v1/sdwan/nodes/:id/approve"},
		{http.MethodPost, "/api/v1/sdwan/nodes/:id/block"},
		{http.MethodPost, "/api/v1/sdwan/nodes/:id/renew"},
		{http.MethodPost, "/api/v1/sdwan/nodes/:id/revoke"},
		{http.MethodGet, "/api/v1/sdwan/enrollment/tokens"},
		{http.MethodPost, "/api/v1/sdwan/enrollment/tokens"},
		{http.MethodDelete, "/api/v1/sdwan/enrollment/tokens/:id"},
		{http.MethodGet, "/api/v1/sdwan/certs"},
		{http.MethodGet, "/api/v1/sdwan/config/deliveries"},
		{http.MethodPost, "/api/v1/sdwan/config/compile"},
		{http.MethodPost, "/api/v1/sdwan/config/deliveries/:id/deliver"},
		{http.MethodPost, "/api/v1/sdwan/config/deliveries/:id/ack"},
		{http.MethodGet, "/api/v1/sdwan/security-domains"},
		{http.MethodPost, "/api/v1/sdwan/security-domains"},
		{http.MethodGet, "/api/v1/sdwan/security-domains/:id"},
		{http.MethodPut, "/api/v1/sdwan/security-domains/:id"},
		{http.MethodDelete, "/api/v1/sdwan/security-domains/:id"},
		{http.MethodGet, "/api/v1/sdwan/policies"},
		{http.MethodPost, "/api/v1/sdwan/policies"},
		{http.MethodGet, "/api/v1/sdwan/policies/:id"},
		{http.MethodPut, "/api/v1/sdwan/policies/:id"},
		{http.MethodDelete, "/api/v1/sdwan/policies/:id"},
		{http.MethodGet, "/api/v1/sdwan/temp-grants"},
		{http.MethodPost, "/api/v1/sdwan/temp-grants"},
		{http.MethodGet, "/api/v1/sdwan/temp-grants/:id"},
		{http.MethodPost, "/api/v1/sdwan/temp-grants/:id/revoke"},
		{http.MethodGet, "/api/v1/sdwan/escape-grants"},
		{http.MethodPost, "/api/v1/sdwan/escape-grants"},
		{http.MethodPost, "/api/v1/sdwan/escape-grants/:id/revoke"},
		{http.MethodPost, "/api/v1/sdwan/grants/reclaim"},
		{http.MethodGet, "/api/v1/sdwan/sessions"},
		{http.MethodGet, "/api/v1/sdwan/sessions/:id"},
		{http.MethodPost, "/api/v1/sdwan/sessions/:id/kick"},
		{http.MethodGet, "/api/v1/sdwan/sessions/:id/trace"},
		{http.MethodPost, "/api/v1/sdwan/sessions/reclaim"},
		{http.MethodGet, "/api/v1/sdwan/audit/traces"},
		{http.MethodPost, "/api/v1/sdwan/audit/verify"},
		{http.MethodGet, "/api/v1/sdwan/audit/data-records"},
		{http.MethodGet, "/api/v1/sdwan/regions"},
		{http.MethodPost, "/api/v1/sdwan/regions"},
		{http.MethodGet, "/api/v1/sdwan/regions/:id"},
		{http.MethodPut, "/api/v1/sdwan/regions/:id"},
		{http.MethodDelete, "/api/v1/sdwan/regions/:id"},
		{http.MethodGet, "/api/v1/sdwan/controller-peers"},
		{http.MethodPost, "/api/v1/sdwan/controller-peers"},
		{http.MethodGet, "/api/v1/sdwan/controller-peers/:id"},
		{http.MethodPut, "/api/v1/sdwan/controller-peers/:id"},
		{http.MethodDelete, "/api/v1/sdwan/controller-peers/:id"},
		{http.MethodPost, "/api/v1/sdwan/controller-peers/:id/sync"},
		{http.MethodGet, "/api/v1/sdwan/ha/leases"},
		{http.MethodGet, "/api/v1/sdwan/ha/leases/:id"},
		{http.MethodPost, "/api/v1/sdwan/ha/leases/:id/release"},
		{http.MethodPost, "/api/v1/public/sdwan/enroll"},
		{http.MethodPost, "/api/v1/public/sdwan/enroll/status"},
		{http.MethodPost, "/api/v1/public/sdwan/enroll/claim"},
		{http.MethodPost, "/api/v1/agent/heartbeat"},
		{http.MethodPost, "/api/v1/agent/config"},
		{http.MethodPost, "/api/v1/agent/config/ack"},
		{http.MethodPost, "/api/v1/agent/credentials/refresh"},
		{http.MethodPost, "/api/v1/agent/sessions"},
		{http.MethodPost, "/api/v1/agent/sessions/renew"},
		{http.MethodPost, "/api/v1/agent/data-records"},
		{http.MethodPost, "/api/v1/agent/data-records/batch"},
	}
	for _, c := range cases {
		if !set[c.method+" "+c.path] {
			t.Errorf("缺少路由 %s %s", c.method, c.path)
		}
	}
}

// TestSDWANRoutesDisabled 验证开关关闭时不注册任何 SDWAN 路由。
func TestSDWANRoutesDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, _ := newAPITestService(t, false)
	engine := router.New(svc.Cfg, svc, api.New(svc))
	for _, r := range engine.Routes() {
		if containsSDWANPath(r.Path) {
			t.Errorf("开关关闭时不应注册 SDWAN 路由: %s %s", r.Method, r.Path)
		}
	}
}

func containsSDWANPath(path string) bool {
	const marker = "/sdwan"
	for i := 0; i+len(marker) <= len(path); i++ {
		if path[i:i+len(marker)] == marker {
			return true
		}
	}
	return false
}

// TestSDWANHandlerAuthAndPerm 验证未登录返回 401、无权限返回 403。
func TestSDWANHandlerAuthAndPerm(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, _ := newAPITestService(t, true)
	engine := router.New(svc.Cfg, svc, api.New(svc))

	// 未携带令牌：Auth 中间件直接 401，不会触碰业务层。
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sdwan/networks", nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录期望 401，实际 %d: %s", w.Code, w.Body.String())
	}

	// 已登录但无权限：用最小引擎注入主体，验证 Perm 中间件拦截。
	r := gin.New()
	r.GET("/probe",
		func(c *gin.Context) { principal.Set(c, &principal.Info{TenantID: 1, UserID: 2}) },
		middleware.Perm("sdwan:network:list"),
		func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"code": 0}) },
	)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("无权限期望 403，实际 %d: %s", w.Code, w.Body.String())
	}

	// 新增策略相关接口同样需要权限拦截。
	r.GET("/probe-policy",
		func(c *gin.Context) { principal.Set(c, &principal.Info{TenantID: 1, UserID: 2}) },
		middleware.Perm("sdwan:policy:list"),
		func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"code": 0}) },
	)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe-policy", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("策略接口无权限期望 403，实际 %d: %s", w.Code, w.Body.String())
	}

	// 未登录访问新增接口也不应放行。
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/sdwan/policies", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录访问策略接口期望 401，实际 %d: %s", w.Code, w.Body.String())
	}

	// 入网令牌与配置编译/回执使用独立权限点，缺权限一律 403。
	for i, code := range []string{
		"sdwan:token:list", "sdwan:token:create", "sdwan:token:delete",
		"sdwan:config:compile", "sdwan:config:ack",
	} {
		probe := "/probe-perm-" + strconv.Itoa(i)
		r.GET(probe,
			func(c *gin.Context) { principal.Set(c, &principal.Info{TenantID: 1, UserID: 2}) },
			middleware.Perm(code),
			func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"code": 0}) },
		)
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, probe, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("无权限访问 %s 期望 403，实际 %d: %s", code, w.Code, w.Body.String())
		}
	}
}

// TestSDWANListNetworksHandler 验证列表处理器按当前租户返回分页数据。
func TestSDWANListNetworksHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, db := newAPITestService(t, true)

	seed := []entity.SDWANNetwork{
		{Base: entity.Base{ID: id.Next()}, TenantID: 1, Name: "租户一网络", Code: "net-t1", Status: 1},
		{Base: entity.Base{ID: id.Next()}, TenantID: 2, Name: "租户二网络", Code: "net-t2", Status: 1},
	}
	if err := db.Create(&seed).Error; err != nil {
		t.Fatalf("写入测试网络失败: %v", err)
	}

	h := api.New(svc)
	r := gin.New()
	r.GET("/networks",
		func(c *gin.Context) { principal.Set(c, &principal.Info{TenantID: 1, UserID: 2}) },
		h.ListSDWANNetworks,
	)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/networks?status=1&page=1&pageSize=10", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
	}

	var body struct {
		Code int `json:"code"`
		Data struct {
			List  []entity.SDWANNetwork `json:"list"`
			Total int64                 `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body.Code != 0 {
		t.Fatalf("期望业务码 0，实际 %d", body.Code)
	}
	if body.Data.Total != 1 || len(body.Data.List) != 1 {
		t.Fatalf("期望仅返回本租户 1 条，实际 total=%d len=%d", body.Data.Total, len(body.Data.List))
	}
	if body.Data.List[0].TenantID != 1 || body.Data.List[0].Code != "net-t1" {
		t.Fatalf("返回了错误租户数据: %+v", body.Data.List[0])
	}
}

// TestSDWANEnrollPublic 验证公开入网接口无需登录且不受 Auth 拦截。
func TestSDWANEnrollPublic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, _ := newAPITestService(t, true)
	engine := router.New(svc.Cfg, svc, api.New(svc))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/public/sdwan/enroll", nil)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	// 请求体为空 -> 参数校验失败 400；关键是未被 Auth 拦成 401。
	if w.Code == http.StatusUnauthorized {
		t.Fatalf("公开入网接口不应要求登录: %s", w.Body.String())
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空请求体期望 400，实际 %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if body.Code == 20001 {
		t.Fatalf("空请求体不应返回未登录错误: %s", w.Body.String())
	}
}
