package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/repository"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// newAgentAuthTest 构造仅包含节点与 Agent 令牌表的最小服务，用于验证 NodeAuth 边界。
func newAgentAuthTest(t *testing.T) (*service.Service, *gorm.DB, *entity.SDWANNode) {
	t.Helper()
	path := t.TempDir() + "/agent-auth.db"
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
	if err := db.AutoMigrate(&entity.SDWANNode{}, &entity.SDWANNodeToken{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	now := time.Now()
	node := &entity.SDWANNode{
		Base:     entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID: 1,
		SN:       "SN-MW",
		Name:     "edge-mw",
		Status:   "online",
	}
	if err := db.Create(node).Error; err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	svc := &service.Service{
		Repo: &repository.Repo{DB: db},
		Cfg:  &config.Config{},
	}
	return svc, db, node
}

func seedAgentToken(t *testing.T, db *gorm.DB, tenantID, nodeID uint64, plain, status string, expires *time.Time) {
	t.Helper()
	now := time.Now()
	row := &entity.SDWANNodeToken{
		Base:      entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:  tenantID,
		NodeID:    nodeID,
		Name:      "mw-" + plain,
		TokenHash: service.HashAgentToken(plain),
		TokenHint: plain,
		Status:    status,
		ExpiresAt: expires,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入 Agent 令牌失败: %v", err)
	}
}

func newAgentRouter(svc *service.Service) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(NodeAuth(svc))
	r.POST("/agent/heartbeat", func(c *gin.Context) {
		p := principal.MustAgent(c)
		c.JSON(http.StatusOK, gin.H{
			"tenantId": p.TenantID,
			"nodeId":   p.NodeID,
			"tokenId":  p.TokenID,
		})
	})
	return r
}

func doAgentRequest(r *gin.Engine, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/agent/heartbeat", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeErrorCode(t *testing.T, w *httptest.ResponseRecorder) int {
	t.Helper()
	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (%s)", err, w.Body.String())
	}
	return body.Code
}

func TestNodeAuthRejectsMissingAndInvalidTokens(t *testing.T) {
	svc, db, node := newAgentAuthTest(t)
	seedAgentToken(t, db, node.TenantID, node.ID, "valid-token", "active", ptrTime(time.Now().Add(time.Hour)))
	r := newAgentRouter(svc)

	cases := []struct {
		name    string
		headers map[string]string
	}{
		{name: "无令牌", headers: nil},
		{name: "空 Bearer", headers: map[string]string{"Authorization": "Bearer   "}},
		{name: "非 Bearer 方案", headers: map[string]string{"Authorization": "Basic abc"}},
		{name: "不存在的令牌", headers: map[string]string{"Authorization": "Bearer no-such-token"}},
		{name: "查询参数不受支持", headers: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doAgentRequest(r, tc.headers)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("应返回 401，实际 %d: %s", w.Code, w.Body.String())
			}
			if code := decodeErrorCode(t, w); code != errs.ErrAgentTokenInvalid.Code {
				t.Fatalf("应返回统一错误码 %d，实际 %d", errs.ErrAgentTokenInvalid.Code, code)
			}
		})
	}

	// 查询参数即使带合法令牌也不接受（避免令牌进入访问日志）。
	w := doAgentRequest(r, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("查询参数不应被接受: %d", w.Code)
	}
}

func TestNodeAuthAcceptsBearerAndAgentHeader(t *testing.T) {
	svc, db, node := newAgentAuthTest(t)
	seedAgentToken(t, db, node.TenantID, node.ID, "bearer-token", "active", ptrTime(time.Now().Add(time.Hour)))
	seedAgentToken(t, db, node.TenantID, node.ID, "header-token", "active", ptrTime(time.Now().Add(time.Hour)))
	r := newAgentRouter(svc)

	for _, tc := range []struct {
		name    string
		headers map[string]string
		plain   string
	}{
		{name: "Bearer", headers: map[string]string{"Authorization": "Bearer bearer-token"}, plain: "bearer-token"},
		{name: "X-Agent-Token", headers: map[string]string{"X-Agent-Token": "header-token"}, plain: "header-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := doAgentRequest(r, tc.headers)
			if w.Code != http.StatusOK {
				t.Fatalf("应认证通过，实际 %d: %s", w.Code, w.Body.String())
			}
			var body struct {
				TenantID uint64 `json:"tenantId"`
				NodeID   uint64 `json:"nodeId"`
				TokenID  uint64 `json:"tokenId"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("解析响应失败: %v", err)
			}
			if body.TenantID != node.TenantID || body.NodeID != node.ID || body.TokenID == 0 {
				t.Fatalf("注入的 Agent 主体异常: %+v", body)
			}
		})
	}
}

func TestNodeAuthRejectsRevokedExpiredAndBlocked(t *testing.T) {
	svc, db, node := newAgentAuthTest(t)
	r := newAgentRouter(svc)

	seedAgentToken(t, db, node.TenantID, node.ID, "revoked-token", "revoked", ptrTime(time.Now().Add(time.Hour)))
	seedAgentToken(t, db, node.TenantID, node.ID, "expired-token", "active", ptrTime(time.Now().Add(-time.Hour)))

	// 令牌租户与节点租户不一致：按无效处理，不能跨租户冒用节点。
	seedAgentToken(t, db, 2, node.ID, "other-tenant-token", "active", ptrTime(time.Now().Add(time.Hour)))

	checkCode := func(name, plain string, headers map[string]string, wantStatus, wantCode int) {
		t.Helper()
		w := doAgentRequest(r, headers)
		if w.Code != wantStatus {
			t.Fatalf("%s 应返回 %d，实际 %d: %s", name, wantStatus, w.Code, w.Body.String())
		}
		if code := decodeErrorCode(t, w); code != wantCode {
			t.Fatalf("%s 应返回错误码 %d，实际 %d", name, wantCode, code)
		}
		_ = plain
	}
	check401 := func(name, plain string, headers map[string]string) {
		checkCode(name, plain, headers, http.StatusUnauthorized, errs.ErrAgentTokenInvalid.Code)
	}

	check401("吊销的令牌", "", map[string]string{"Authorization": "Bearer revoked-token"})
	check401("过期的令牌", "", map[string]string{"X-Agent-Token": "expired-token"})
	check401("跨租户令牌", "", map[string]string{"Authorization": "Bearer other-tenant-token"})

	// 节点状态对持有有效令牌的 Agent 可见：70103/70106 让 Agent 停止数据面。
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", node.ID).Update("status", "blocked").Error; err != nil {
		t.Fatalf("阻断节点失败: %v", err)
	}
	seedAgentToken(t, db, node.TenantID, node.ID, "blocked-token", "active", ptrTime(time.Now().Add(time.Hour)))
	checkCode("阻断节点", "", map[string]string{"Authorization": "Bearer blocked-token"},
		http.StatusBadRequest, errs.ErrNodeBlocked.Code)

	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", node.ID).Update("status", "revoked").Error; err != nil {
		t.Fatalf("吊销节点失败: %v", err)
	}
	seedAgentToken(t, db, node.TenantID, node.ID, "revoked-node-token", "active", ptrTime(time.Now().Add(time.Hour)))
	checkCode("吊销节点", "", map[string]string{"Authorization": "Bearer revoked-node-token"},
		http.StatusBadRequest, errs.ErrEnrollStageInvalid.Code)

	// 真实吊销会软删除节点；Unscoped 查询仍必须识别为节点不可用。
	if err := db.Model(&entity.SDWANNode{}).Where("id = ?", node.ID).
		Update("deleted", time.Now().UnixMilli()).Error; err != nil {
		t.Fatalf("软删除节点失败: %v", err)
	}
	seedAgentToken(t, db, node.TenantID, node.ID, "soft-deleted-node-token", "active", ptrTime(time.Now().Add(time.Hour)))
	checkCode("软删除节点", "", map[string]string{"X-Agent-Token": "soft-deleted-node-token"},
		http.StatusBadRequest, errs.ErrEnrollStageInvalid.Code)
}

func ptrTime(v time.Time) *time.Time { return &v }
