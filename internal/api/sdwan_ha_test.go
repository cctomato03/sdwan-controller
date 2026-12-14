package api_test

// 本文件覆盖 WS4-4d 的 HA 管理端接口（区域领导租约）：
// 鉴权/权限拦截、列表过滤与分页、单区域详情、管理端强制释放、
// 跨租户隔离、非法路径参数与非法状态过滤，以及租约令牌绝不回显。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/internal/api"
	"github.com/cctomato03/sdwan-controller/internal/middleware"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/router"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// newSDWANHATestEngine 构建只挂 HA handler 的最小引擎，并注入指定租户主体。
func newSDWANHATestEngine(svc *service.Service, tenantID uint64) *gin.Engine {
	h := api.New(svc)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		principal.Set(c, &principal.Info{TenantID: tenantID, UserID: 2})
	})
	r.GET("/ha/leases", h.ListSDWANHALeases)
	r.GET("/ha/leases/:id", h.GetSDWANHALease)
	r.POST("/ha/leases/:id/release", h.ReleaseSDWANHALease)
	return r
}

func sdwanHACall(t *testing.T, r *gin.Engine, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

// decodeSDWANHACode 解析响应业务码与 data 原文。
func decodeSDWANHACode(t *testing.T, w *httptest.ResponseRecorder) (int, json.RawMessage) {
	t.Helper()
	var body struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v body=%s", err, w.Body.String())
	}
	return body.Code, body.Data
}

func decodeSDWANHALease(t *testing.T, raw json.RawMessage) service.SDWANHALeaseView {
	t.Helper()
	var v service.SDWANHALeaseView
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("解析租约视图失败: %v raw=%s", err, raw)
	}
	return v
}

// TestSDWANHALeaseAuthAndPerm 未登录 401，无 permission 403。
func TestSDWANHALeaseAuthAndPerm(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, _ := newAPITestService(t, true)
	engine := router.New(svc.Cfg, svc, api.New(svc))

	// 未携带令牌：Auth 中间件直接 401。
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/sdwan/ha/leases"},
		{http.MethodGet, "/api/v1/sdwan/ha/leases/1"},
		{http.MethodPost, "/api/v1/sdwan/ha/leases/1/release"},
	} {
		w := sdwanHACall(t, engine, c.method, c.path)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("未登录访问 %s %s 期望 401，实际 %d: %s", c.method, c.path, w.Code, w.Body.String())
		}
	}

	// 已登录但无权限：Perm 中间件拦截。
	r := gin.New()
	setPrincipal := func(c *gin.Context) { principal.Set(c, &principal.Info{TenantID: 1, UserID: 2}) }
	ok := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"code": 0}) }
	r.GET("/probe-list", setPrincipal, middleware.Perm("sdwan:ha:list"), ok)
	r.POST("/probe-release", setPrincipal, middleware.Perm("sdwan:ha:update"), ok)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/probe-list"},
		{http.MethodPost, "/probe-release"},
	} {
		w := sdwanHACall(t, r, c.method, c.path)
		if w.Code != http.StatusForbidden {
			t.Fatalf("无权限访问 %s 期望 403，实际 %d: %s", c.path, w.Code, w.Body.String())
		}
	}
}

// TestSDWANHALeaseHandlerFlow 覆盖列表/详情/强制释放与租户隔离。
func TestSDWANHALeaseHandlerFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, _ := newAPITestService(t, true)
	ctx := context.Background()
	p1 := &principal.Info{TenantID: 1, UserID: 2}

	hq, err := svc.CreateSDWANRegion(ctx, &service.SDWANRegionReq{
		Name: "总部", Code: "ha-api-hq", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建区域失败: %v", err)
	}
	other, err := svc.CreateSDWANRegion(ctx, &service.SDWANRegionReq{
		Name: "空闲区域", Code: "ha-api-idle", Level: 1, Status: 1,
	}, p1)
	if err != nil {
		t.Fatalf("创建区域失败: %v", err)
	}

	lease, ok, err := svc.AcquireSDWANHALeadership(ctx, hq.ID, "ctrl-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("抢占租约失败 ok=%v err=%v", ok, err)
	}
	if lease.Token == "" {
		t.Fatal("租约令牌不应为空")
	}
	regionPath := strconv.FormatUint(hq.ID, 10)
	idlePath := strconv.FormatUint(other.ID, 10)

	engine := newSDWANHATestEngine(svc, 1)

	// 列表：两个区域，其中总部为 leader。
	w := sdwanHACall(t, engine, http.MethodGet, "/ha/leases?page=1&pageSize=10")
	if w.Code != http.StatusOK {
		t.Fatalf("列表期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	code, raw := decodeSDWANHACode(t, w)
	if code != 0 {
		t.Fatalf("列表期望业务码 0，实际 %d: %s", code, w.Body.String())
	}
	var page struct {
		List     []service.SDWANHALeaseView `json:"list"`
		Total    int64                      `json:"total"`
		Page     int                        `json:"page"`
		PageSize int                        `json:"pageSize"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("解析分页数据失败: %v", err)
	}
	if page.Total != 2 || len(page.List) != 2 || page.Page != 1 || page.PageSize != 10 {
		t.Fatalf("分页结果异常: %+v", page)
	}
	leader, idle := page.List[0], page.List[1]
	if leader.RegionID != hq.ID || leader.Status != "active" || !leader.Leader || leader.Holder != "ctrl-a" {
		t.Fatalf("总部租约视图异常: %+v", leader)
	}
	if idle.RegionID != other.ID || idle.Status != "none" || idle.Leader {
		t.Fatalf("空闲区域视图异常: %+v", idle)
	}

	// 令牌不得出现在任何响应里。
	if strings.Contains(w.Body.String(), lease.Token) || strings.Contains(w.Body.String(), `"token"`) {
		t.Fatalf("列表响应泄漏租约令牌: %s", w.Body.String())
	}

	// 状态过滤与按区域过滤。
	w = sdwanHACall(t, engine, http.MethodGet, "/ha/leases?status=active&page=1&pageSize=10")
	_, raw = decodeSDWANHACode(t, w)
	var filtered struct {
		List  []service.SDWANHALeaseView `json:"list"`
		Total int64                      `json:"total"`
	}
	if err := json.Unmarshal(raw, &filtered); err != nil {
		t.Fatalf("解析过滤结果失败: %v", err)
	}
	if filtered.Total != 1 || len(filtered.List) != 1 || filtered.List[0].RegionID != hq.ID {
		t.Fatalf("按 active 过滤异常: %+v", filtered)
	}
	w = sdwanHACall(t, engine, http.MethodGet, "/ha/leases?status=none&page=1&pageSize=10")
	_, raw = decodeSDWANHACode(t, w)
	if err := json.Unmarshal(raw, &filtered); err != nil {
		t.Fatalf("解析过滤结果失败: %v", err)
	}
	if filtered.Total != 1 || len(filtered.List) != 1 || filtered.List[0].RegionID != other.ID {
		t.Fatalf("按 none 过滤异常: %+v", filtered)
	}
	w = sdwanHACall(t, engine, http.MethodGet, "/ha/leases?regionId="+regionPath+"&page=1&pageSize=10")
	_, raw = decodeSDWANHACode(t, w)
	if err := json.Unmarshal(raw, &filtered); err != nil {
		t.Fatalf("解析过滤结果失败: %v", err)
	}
	if filtered.Total != 1 || len(filtered.List) != 1 || filtered.List[0].RegionID != hq.ID {
		t.Fatalf("按区域过滤异常: %+v", filtered)
	}

	// 非法状态过滤 → 10001。
	w = sdwanHACall(t, engine, http.MethodGet, "/ha/leases?status=bogus")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法状态期望 400，实际 %d: %s", w.Code, w.Body.String())
	}
	if code, _ := decodeSDWANHACode(t, w); code != errs.ErrBadRequest.Code {
		t.Fatalf("非法状态期望业务码 %d，实际 %d", errs.ErrBadRequest.Code, code)
	}

	// 详情：有效租约 leader=true，响应不含令牌。
	w = sdwanHACall(t, engine, http.MethodGet, "/ha/leases/"+regionPath)
	if w.Code != http.StatusOK {
		t.Fatalf("详情期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	code, raw = decodeSDWANHACode(t, w)
	if code != 0 {
		t.Fatalf("详情期望业务码 0，实际 %d", code)
	}
	view := decodeSDWANHALease(t, raw)
	if view.RegionID != hq.ID || view.Status != "active" || !view.Leader || view.Holder != "ctrl-a" || view.ExpiresAt == nil {
		t.Fatalf("有效租约详情异常: %+v", view)
	}
	if strings.Contains(w.Body.String(), lease.Token) || strings.Contains(w.Body.String(), `"token"`) {
		t.Fatalf("详情响应泄漏租约令牌: %s", w.Body.String())
	}

	// 详情：无租约区域返回 none。
	w = sdwanHACall(t, engine, http.MethodGet, "/ha/leases/"+idlePath)
	_, raw = decodeSDWANHACode(t, w)
	view = decodeSDWANHALease(t, raw)
	if view.RegionID != other.ID || view.Status != "none" || view.Leader || view.ExpiresAt != nil {
		t.Fatalf("无租约详情异常: %+v", view)
	}

	// 非法路径 ID → 10001。
	for _, path := range []string{"/ha/leases/0", "/ha/leases/abc"} {
		w = sdwanHACall(t, engine, http.MethodGet, path)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法 ID %s 期望 400，实际 %d: %s", path, w.Code, w.Body.String())
		}
		if code, _ := decodeSDWANHACode(t, w); code != errs.ErrBadRequest.Code {
			t.Fatalf("非法 ID %s 期望业务码 %d，实际 %d", path, errs.ErrBadRequest.Code, code)
		}
	}

	// 跨租户查询与强制释放都返回区域不存在（70606）。
	otherTenantEngine := newSDWANHATestEngine(svc, 2)
	w = sdwanHACall(t, otherTenantEngine, http.MethodGet, "/ha/leases/"+regionPath)
	if code, _ := decodeSDWANHACode(t, w); code != errs.ErrRegionNotFound.Code {
		t.Fatalf("跨租户详情期望 %d，实际 %d: %s", errs.ErrRegionNotFound.Code, code, w.Body.String())
	}
	w = sdwanHACall(t, otherTenantEngine, http.MethodPost, "/ha/leases/"+regionPath+"/release")
	if code, _ := decodeSDWANHACode(t, w); code != errs.ErrRegionNotFound.Code {
		t.Fatalf("跨租户释放期望 %d，实际 %d: %s", errs.ErrRegionNotFound.Code, code, w.Body.String())
	}

	// 跨租户列表为空。
	w = sdwanHACall(t, otherTenantEngine, http.MethodGet, "/ha/leases?page=1&pageSize=10")
	_, raw = decodeSDWANHACode(t, w)
	var empty struct {
		List  []service.SDWANHALeaseView `json:"list"`
		Total int64                      `json:"total"`
	}
	if err := json.Unmarshal(raw, &empty); err != nil {
		t.Fatalf("解析列表失败: %v", err)
	}
	if empty.Total != 0 || len(empty.List) != 0 {
		t.Fatalf("跨租户列表应为空，实际 %+v", empty)
	}

	// 对无租约区域强制释放：没有记录，返回 none。
	w = sdwanHACall(t, engine, http.MethodPost, "/ha/leases/"+idlePath+"/release")
	_, raw = decodeSDWANHACode(t, w)
	view = decodeSDWANHALease(t, raw)
	if view.Status != "none" || view.Leader {
		t.Fatalf("无租约区域强制释放应保持 none，实际 %+v", view)
	}

	// 强制释放有效租约 → released，且 leader 不再为 true。
	w = sdwanHACall(t, engine, http.MethodPost, "/ha/leases/"+regionPath+"/release")
	if w.Code != http.StatusOK {
		t.Fatalf("强制释放期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	_, raw = decodeSDWANHACode(t, w)
	view = decodeSDWANHALease(t, raw)
	if view.RegionID != hq.ID || view.Status != "released" || view.Leader {
		t.Fatalf("强制释放后的租约视图异常: %+v", view)
	}
	if strings.Contains(w.Body.String(), lease.Token) || strings.Contains(w.Body.String(), `"token"`) {
		t.Fatalf("释放响应泄漏租约令牌: %s", w.Body.String())
	}

	// 释放后按 released 过滤可查到。
	w = sdwanHACall(t, engine, http.MethodGet, "/ha/leases?status=released&page=1&pageSize=10")
	_, raw = decodeSDWANHACode(t, w)
	if err := json.Unmarshal(raw, &filtered); err != nil {
		t.Fatalf("解析过滤结果失败: %v", err)
	}
	if filtered.Total != 1 || len(filtered.List) != 1 || filtered.List[0].RegionID != hq.ID {
		t.Fatalf("按 released 过滤异常: %+v", filtered)
	}
}
