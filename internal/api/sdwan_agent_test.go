package api_test

// 本文件从 HTTP 层验证 Agent 侧接口（/api/v1/agent/*）：
// 令牌鉴权拒绝矩阵、节点状态隔离、心跳、配置拉取/回执的节点隔离与参数校验、
// 凭据刷新。请求全程经过完整路由引擎，因此 RateLimit 与 NodeAuth 均为真实中间件。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/api"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/router"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// sdwanWinAbsDir 返回跨平台合法的绝对路径（JSON 安全：使用正斜杠）。
func sdwanWinAbsDir() string {
	return filepath.ToSlash(filepath.Join(os.TempDir(), "sdwan-api-test"))
}

const apiAgentPlain = "api-agent-token-0123456789"

// seedAPINode 写入一个租户节点。
func seedAPINode(t *testing.T, db *gorm.DB, tenantID uint64, sn, status string) *entity.SDWANNode {
	t.Helper()
	now := time.Now()
	node := &entity.SDWANNode{
		Base:     entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID: tenantID,
		SN:       sn,
		Name:     "edge-" + sn,
		Status:   status,
	}
	if err := db.Create(node).Error; err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	return node
}

// seedAPIAgentToken 写入节点长期令牌（库中只保留哈希）。
func seedAPIAgentToken(t *testing.T, db *gorm.DB, node *entity.SDWANNode, plain, status string, expires *time.Time) {
	t.Helper()
	now := time.Now()
	row := &entity.SDWANNodeToken{
		Base:      entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:  node.TenantID,
		NodeID:    node.ID,
		Name:      "api-" + plain,
		TokenHash: service.HashAgentToken(plain),
		TokenHint: plain,
		Status:    status,
		ExpiresAt: expires,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入 Agent 令牌失败: %v", err)
	}
}

// newSDWANAgentEngine 构建开启 SDWAN 的完整路由引擎。
func newSDWANAgentEngine(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc, db := newAPITestService(t, true)
	return router.New(svc.Cfg, svc, api.New(svc)), db
}

// doAgentRequest 发送 Agent 侧 POST 请求；token 为空表示不带鉴权头。
func doAgentRequest(t *testing.T, engine *gin.Engine, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Agent-Token", token)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// apiEnvelope 统一响应体；Data 保留原始字节便于区分字符串数字与空数组。
type apiEnvelope struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

func decodeAPIEnvelope(t *testing.T, w *httptest.ResponseRecorder) apiEnvelope {
	t.Helper()
	var env apiEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (%s)", err, w.Body.String())
	}
	return env
}

// requireAPIError 断言 HTTP 状态码与业务错误码。
func requireAPIError(t *testing.T, w *httptest.ResponseRecorder, wantStatus int, wantCode int) {
	t.Helper()
	if w.Code != wantStatus {
		t.Fatalf("期望 HTTP %d，实际 %d: %s", wantStatus, w.Code, w.Body.String())
	}
	if got := decodeAPIEnvelope(t, w).Code; got != wantCode {
		t.Fatalf("期望业务码 %d，实际 %d: %s", wantCode, got, w.Body.String())
	}
}

// TestSDWANAgentRejectsMissingToken 验证无令牌与未知令牌均被 NodeAuth 拦为 401/70110。
func TestSDWANAgentRejectsMissingToken(t *testing.T) {
	engine, _ := newSDWANAgentEngine(t)

	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "无令牌", token: ""},
		{name: "未知令牌", token: "no-such-token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := doAgentRequest(t, engine, "/api/v1/agent/heartbeat", tc.token, "{}")
			requireAPIError(t, w, http.StatusUnauthorized, errs.ErrAgentTokenInvalid.Code)
		})
	}
}

// TestSDWANAgentRejectsUnavailableNode 验证持有有效令牌时，节点阻断/吊销/软删除
// 分别映射为 70103 / 70106，且均为 HTTP 400（而不是 403/404）。
func TestSDWANAgentRejectsUnavailableNode(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		softDelete bool
		wantCode   int
	}{
		{name: "阻断节点", status: "blocked", wantCode: errs.ErrNodeBlocked.Code},
		{name: "吊销节点", status: "revoked", wantCode: errs.ErrEnrollStageInvalid.Code},
		{name: "软删除节点", status: "online", softDelete: true, wantCode: errs.ErrEnrollStageInvalid.Code},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, db := newSDWANAgentEngine(t)
			node := seedAPINode(t, db, 1, "SN-"+tc.name, tc.status)
			seedAPIAgentToken(t, db, node, apiAgentPlain, "active", ptrTimeAPI(time.Now().Add(time.Hour)))
			if tc.softDelete {
				if err := db.Model(&entity.SDWANNode{}).Where("id = ?", node.ID).
					Update("deleted", time.Now().UnixMilli()).Error; err != nil {
					t.Fatalf("软删除节点失败: %v", err)
				}
			}
			w := doAgentRequest(t, engine, "/api/v1/agent/heartbeat", apiAgentPlain, "{}")
			requireAPIError(t, w, http.StatusBadRequest, tc.wantCode)
		})
	}
}

// TestSDWANAgentHeartbeatSuccess 验证心跳成功路径：节点转 online、返回本节点 ID
// 字符串与空网络数组。
func TestSDWANAgentHeartbeatSuccess(t *testing.T) {
	engine, db := newSDWANAgentEngine(t)
	node := seedAPINode(t, db, 1, "SN-HB", "offline")
	seedAPIAgentToken(t, db, node, apiAgentPlain, "active", ptrTimeAPI(time.Now().Add(time.Hour)))

	w := doAgentRequest(t, engine, "/api/v1/agent/heartbeat", apiAgentPlain,
		`{"agentVersion":"test","nebulaVersion":"1.9.0","health":95}`)
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	env := decodeAPIEnvelope(t, w)
	if env.Code != 0 {
		t.Fatalf("期望业务码 0，实际 %d: %s", env.Code, w.Body.String())
	}
	var data struct {
		NodeID     string            `json:"nodeId"`
		NodeStatus string            `json:"nodeStatus"`
		Networks   []json.RawMessage `json:"networks"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析心跳响应失败: %v (%s)", err, env.Data)
	}
	if data.NodeID != strconv.FormatUint(node.ID, 10) {
		t.Fatalf("nodeId 应为 JSON 字符串 %d，实际 %q", node.ID, data.NodeID)
	}
	if data.NodeStatus != "online" {
		t.Fatalf("心跳后节点状态应为 online，实际 %q", data.NodeStatus)
	}
	if data.Networks == nil {
		t.Fatalf("networks 应为 JSON 数组（无绑定即 []），实际 null")
	}
	if len(data.Networks) != 0 {
		t.Fatalf("无绑定时 networks 应为空，实际 %s", env.Data)
	}

	// 落库：last_seen 已写入、状态转为 online。
	var reloaded entity.SDWANNode
	if err := db.Where("id = ?", node.ID).Take(&reloaded).Error; err != nil {
		t.Fatalf("回查节点失败: %v", err)
	}
	if reloaded.Status != "online" || reloaded.LastSeen == nil {
		t.Fatalf("心跳未落库: status=%q lastSeen=%v", reloaded.Status, reloaded.LastSeen)
	}
}

// TestSDWANAgentConfigAckIsolatedByNode 验证节点 A 的回执无法命中节点 B 的下发记录。
func TestSDWANAgentConfigAckIsolatedByNode(t *testing.T) {
	engine, db := newSDWANAgentEngine(t)
	nodeA := seedAPINode(t, db, 1, "SN-A", "online")
	nodeB := seedAPINode(t, db, 1, "SN-B", "online")
	seedAPIAgentToken(t, db, nodeA, apiAgentPlain, "active", ptrTimeAPI(time.Now().Add(time.Hour)))

	now := time.Now()
	delivery := &entity.SDWANConfigDelivery{
		BaseLite:  entity.BaseLite{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:  1,
		NodeID:    nodeB.ID,
		NetworkID: 5,
		Version:   1,
		Status:    "delivered",
	}
	if err := db.Create(delivery).Error; err != nil {
		t.Fatalf("写入下发记录失败: %v", err)
	}

	body := `{"deliveryId":"` + strconv.FormatUint(delivery.ID, 10) + `","version":1,"success":true}`
	w := doAgentRequest(t, engine, "/api/v1/agent/config/ack", apiAgentPlain, body)
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrConfigDeliveryNotFound.Code)

	// 节点 B 的记录不应被节点 A 改写。
	var reloaded entity.SDWANConfigDelivery
	if err := db.Where("id = ?", delivery.ID).Take(&reloaded).Error; err != nil {
		t.Fatalf("回查下发记录失败: %v", err)
	}
	if reloaded.Status != "delivered" {
		t.Fatalf("跨节点回执不应改写他人记录，实际状态 %q", reloaded.Status)
	}
}

// TestSDWANAgentConfigPullValidation 验证配置拉取的参数校验与绑定检查。
func TestSDWANAgentConfigPullValidation(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantCode   int
		wantStatus int
	}{
		{name: "空请求体", body: "", wantCode: errs.ErrBadRequest.Code, wantStatus: http.StatusBadRequest},
		{name: "缺少 networkId", body: `{"rootDir":"/var/lib/sdwan"}`, wantCode: errs.ErrBadRequest.Code, wantStatus: http.StatusBadRequest},
		{name: "相对 rootDir", body: `{"networkId":"5","rootDir":"relative/dir"}`, wantCode: errs.ErrBadRequest.Code, wantStatus: http.StatusBadRequest},
		{name: "根目录 rootDir", body: `{"networkId":"5","rootDir":"/"}`, wantCode: errs.ErrBadRequest.Code, wantStatus: http.StatusBadRequest},
		{name: "无节点网络绑定", body: `{"networkId":"5","rootDir":"` + sdwanWinAbsDir() + `"}`, wantCode: errs.ErrNodeNetworkNotFound.Code, wantStatus: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, db := newSDWANAgentEngine(t)
			node := seedAPINode(t, db, 1, "SN-PULL", "online")
			seedAPIAgentToken(t, db, node, apiAgentPlain, "active", ptrTimeAPI(time.Now().Add(time.Hour)))

			w := doAgentRequest(t, engine, "/api/v1/agent/config", apiAgentPlain, tc.body)
			requireAPIError(t, w, tc.wantStatus, tc.wantCode)
		})
	}
}

// TestSDWANAgentRefreshCredentials 验证无证书时刷新返回空数组而非 null，
// 且不因缺少证书报错。
func TestSDWANAgentRefreshCredentials(t *testing.T) {
	engine, db := newSDWANAgentEngine(t)
	node := seedAPINode(t, db, 1, "SN-CRED", "online")
	seedAPIAgentToken(t, db, node, apiAgentPlain, "active", ptrTimeAPI(time.Now().Add(time.Hour)))

	w := doAgentRequest(t, engine, "/api/v1/agent/credentials/refresh", apiAgentPlain, "")
	if w.Code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	env := decodeAPIEnvelope(t, w)
	if env.Code != 0 {
		t.Fatalf("期望业务码 0，实际 %d: %s", env.Code, w.Body.String())
	}
	var data struct {
		NodeID      string            `json:"nodeId"`
		Credentials []json.RawMessage `json:"credentials"`
		Mgmt        json.RawMessage   `json:"mgmt"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		t.Fatalf("解析凭据响应失败: %v (%s)", err, env.Data)
	}
	if data.NodeID != strconv.FormatUint(node.ID, 10) {
		t.Fatalf("nodeId 应为 JSON 字符串 %d，实际 %q", node.ID, data.NodeID)
	}
	if data.Credentials == nil || len(data.Credentials) != 0 {
		t.Fatalf("无证书时 credentials 应为 []，实际 %s", env.Data)
	}
	if len(data.Mgmt) != 0 && string(data.Mgmt) != "null" {
		t.Fatalf("无管理通道证书时 mgmt 应为 null，实际 %s", data.Mgmt)
	}
}

func ptrTimeAPI(v time.Time) *time.Time { return &v }
