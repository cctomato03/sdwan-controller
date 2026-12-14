package api_test

// 本文件覆盖 WS3-3a 的 HTTP 入口：
//   - Agent 侧会话创建/续期、数据记录上报（凭 sdwan_node_token 识别租户与节点）；
//   - 管理侧会话列表/详情/强制下线/回收、会话 trace、审计链校验与数据记录查询。
//
// 管理侧处理器通过 principal.Set 注入主体后直接挂载，避免依赖完整登录链路；
// Agent 侧复用 sdwan_agent_test.go 的令牌夹具。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/api"
	"github.com/cctomato03/sdwan-controller/internal/middleware"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// adminProbe 以指定租户主体挂载会话/审计管理处理器。
func adminProbe(t *testing.T, svc *service.Service, tenantID, userID uint64) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	h := api.New(svc)
	inject := func(c *gin.Context) {
		principal.Set(c, &principal.Info{TenantID: tenantID, UserID: userID})
	}
	r := gin.New()
	r.GET("/sessions", inject, h.ListSDWANSessions)
	r.GET("/sessions/:id", inject, h.GetSDWANSession)
	r.POST("/sessions/:id/kick", inject, h.KickSDWANSession)
	r.GET("/sessions/:id/trace", inject, h.TraceSDWANSession)
	r.POST("/sessions/reclaim", inject, h.ReclaimSDWANSessions)
	r.GET("/audit/traces", inject, h.ListSDWANTraces)
	r.POST("/audit/verify", inject, h.VerifySDWANTraceChain)
	r.GET("/audit/data-records", inject, h.ListSDWANDataRecords)
	return r
}

// seedAPINodeNetwork 写入节点与虚拟网络的绑定关系（会话/数据记录的前置条件）。
func seedAPINodeNetwork(t *testing.T, db *gorm.DB, node *entity.SDWANNode, networkID, subnetID uint64) *entity.SDWANNodeNetwork {
	t.Helper()
	now := time.Now()
	row := &entity.SDWANNodeNetwork{
		Base:      entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:  node.TenantID,
		NodeID:    node.ID,
		NetworkID: networkID,
		SubnetID:  subnetID,
		Status:    "active",
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入节点网络绑定失败: %v", err)
	}
	return row
}

// seedAPISession 直接写入一条会话，用于管理侧查询/回收等场景。
func seedAPISession(t *testing.T, db *gorm.DB, tenantID, nodeID, networkID uint64, key, status string, expiresAt time.Time) *entity.SDWANSession {
	t.Helper()
	// 统一使用 UTC：服务层以 time.Now().UTC() 参与 expires_at 比较，
	// SQLite 按字符串比较时间，本地时区偏移会让本地时间行误判为未到期。
	now := time.Now().UTC()
	row := &entity.SDWANSession{
		Base:       entity.Base{ID: id.Next(), CreateTime: now, UpdateTime: &now},
		TenantID:   tenantID,
		Name:       "seed-" + key,
		NodeID:     nodeID,
		NetworkID:  networkID,
		SessionKey: key,
		StartedAt:  now,
		ExpiresAt:  expiresAt.UTC(),
		Status:     status,
	}
	if err := db.Create(row).Error; err != nil {
		t.Fatalf("写入会话失败: %v", err)
	}
	return row
}

// sessionPath 拼装会话子路径。
func sessionPath(suffix string, sessionID uint64) string {
	return "/sessions/" + strconv.FormatUint(sessionID, 10) + suffix
}

// doAdminRequest 发送管理侧请求；body 非空时按 JSON 提交。
func doAdminRequest(t *testing.T, engine *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// adminPageBody 分页响应信封。
type adminPageBody[T any] struct {
	Code int `json:"code"`
	Data struct {
		List  []T   `json:"list"`
		Total int64 `json:"total"`
	} `json:"data"`
}

// decodeAdminPage 解析分页响应并断言业务码为 0。
func decodeAdminPage[T any](t *testing.T, w *httptest.ResponseRecorder) ([]T, int64) {
	t.Helper()
	var body adminPageBody[T]
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析分页响应失败: %v (%s)", err, w.Body.String())
	}
	if body.Code != 0 {
		t.Fatalf("期望业务码 0，实际 %d: %s", body.Code, w.Body.String())
	}
	return body.Data.List, body.Data.Total
}

// TestSDWANAgentSessionLifecycle 验证 Agent 创建/续期会话的成功与拒绝路径。
func TestSDWANAgentSessionLifecycle(t *testing.T) {
	engine, db := newSDWANAgentEngine(t)
	node := seedAPINode(t, db, 1, "sn-sess", "approved")
	seedAPIAgentToken(t, db, node, apiAgentPlain, "active", nil)
	binding := seedAPINodeNetwork(t, db, node, 9001, 0)

	// 无令牌：NodeAuth 直接拒绝。
	w := doAgentRequest(t, engine, "/api/v1/agent/sessions", "", `{}`)
	requireAPIError(t, w, http.StatusUnauthorized, errs.ErrAgentTokenInvalid.Code)

	// 缺少虚拟网络 ID。
	w = doAgentRequest(t, engine, "/api/v1/agent/sessions", apiAgentPlain, `{"name":"s"}`)
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrBadRequest.Code)

	// 节点未绑定目标网络。
	w = doAgentRequest(t, engine, "/api/v1/agent/sessions", apiAgentPlain, `{"networkId":"123456"}`)
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrNodeNetworkNotFound.Code)

	// 创建成功：租户与节点由令牌决定，子网沿用绑定记录（此处为 0，不分配 IP）。
	body := fmt.Sprintf(`{"networkId":"%d","name":"office","ttlSeconds":3600,"survivalSec":300}`, binding.NetworkID)
	w = doAgentRequest(t, engine, "/api/v1/agent/sessions", apiAgentPlain, body)
	if w.Code != http.StatusOK {
		t.Fatalf("创建会话期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var created entity.SDWANSession
	if err := json.Unmarshal(decodeAPIEnvelope(t, w).Data, &created); err != nil {
		t.Fatalf("解析会话失败: %v", err)
	}
	if created.TenantID != 1 || created.NodeID != node.ID || created.Status != "active" || created.SessionKey == "" {
		t.Fatalf("会话字段异常: %+v", created)
	}

	// 续期成功。
	renewBody := fmt.Sprintf(`{"sessionKey":%q,"ttlSeconds":7200}`, created.SessionKey)
	w = doAgentRequest(t, engine, "/api/v1/agent/sessions/renew", apiAgentPlain, renewBody)
	if w.Code != http.StatusOK {
		t.Fatalf("续期期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var renewed entity.SDWANSession
	if err := json.Unmarshal(decodeAPIEnvelope(t, w).Data, &renewed); err != nil {
		t.Fatalf("解析续期结果失败: %v", err)
	}
	if renewed.RenewedAt == nil || !renewed.ExpiresAt.After(created.ExpiresAt) {
		t.Fatalf("续期未延长有效期: %+v", renewed)
	}

	// 会话密钥为空。
	w = doAgentRequest(t, engine, "/api/v1/agent/sessions/renew", apiAgentPlain, `{"ttlSeconds":60}`)
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrBadRequest.Code)

	// 未知会话密钥。
	w = doAgentRequest(t, engine, "/api/v1/agent/sessions/renew", apiAgentPlain, `{"sessionKey":"not-exist"}`)
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrSessionNotFound.Code)

	// 已过期的 active 会话：续期返回 70502，并标记为 expired。
	expired := seedAPISession(t, db, 1, node.ID, binding.NetworkID, "expired-key", "active", time.Now().Add(-time.Minute))
	w = doAgentRequest(t, engine, "/api/v1/agent/sessions/renew", apiAgentPlain, `{"sessionKey":"expired-key"}`)
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrSessionExpired.Code)
	var afterExpire entity.SDWANSession
	if err := db.First(&afterExpire, expired.ID).Error; err != nil {
		t.Fatalf("查询过期会话失败: %v", err)
	}
	if afterExpire.Status != "expired" {
		t.Fatalf("过期会话未被标记: %s", afterExpire.Status)
	}
}

// TestSDWANAgentDataRecord 验证数据记录上报的成功与校验路径。
func TestSDWANAgentDataRecord(t *testing.T) {
	engine, db := newSDWANAgentEngine(t)
	node := seedAPINode(t, db, 1, "sn-record", "approved")
	seedAPIAgentToken(t, db, node, apiAgentPlain, "active", nil)
	binding := seedAPINodeNetwork(t, db, node, 9001, 0)

	// 未绑定网络。
	w := doAgentRequest(t, engine, "/api/v1/agent/data-records", apiAgentPlain, `{"networkId":"444","kind":"flow","payload":"{}"}`)
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrNodeNetworkNotFound.Code)

	// 记录类型为空。
	w = doAgentRequest(t, engine, "/api/v1/agent/data-records", apiAgentPlain,
		fmt.Sprintf(`{"networkId":"%d","payload":"{}"}`, binding.NetworkID))
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrBadRequest.Code)

	// 成功上报：返回内容哈希。
	body := fmt.Sprintf(`{"networkId":"%d","kind":"flow","payload":"{\"bytes\":1024}"}`, binding.NetworkID)
	w = doAgentRequest(t, engine, "/api/v1/agent/data-records", apiAgentPlain, body)
	if w.Code != http.StatusOK {
		t.Fatalf("上报数据记录期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var record entity.SDWANDataRecord
	if err := json.Unmarshal(decodeAPIEnvelope(t, w).Data, &record); err != nil {
		t.Fatalf("解析数据记录失败: %v", err)
	}
	if record.TenantID != 1 || record.NodeID != node.ID || len(record.Hash) != 64 || record.Kind != "flow" {
		t.Fatalf("数据记录字段异常: %+v", record)
	}
}

// TestSDWANAgentDataRecordBatch 验证批量上报的「全有或全无」语义与上限约束。
func TestSDWANAgentDataRecordBatch(t *testing.T) {
	engine, db := newSDWANAgentEngine(t)
	node := seedAPINode(t, db, 1, "sn-record-batch", "approved")
	seedAPIAgentToken(t, db, node, apiAgentPlain, "active", nil)
	binding := seedAPINodeNetwork(t, db, node, 9101, 0)

	countRecords := func() int64 {
		var n int64
		if err := db.Model(&entity.SDWANDataRecord{}).Count(&n).Error; err != nil {
			t.Fatalf("统计数据记录失败: %v", err)
		}
		return n
	}
	post := func(req *service.SDWANDataRecordBatchReq) *httptest.ResponseRecorder {
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("序列化批量请求失败: %v", err)
		}
		return doAgentRequest(t, engine, "/api/v1/agent/data-records/batch", apiAgentPlain, string(body))
	}

	// 空批次。
	w := post(&service.SDWANDataRecordBatchReq{})
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrBadRequest.Code)

	// 超过条数上限（201 条）。
	over := make([]service.SDWANDataRecordAppendReq, 0, 201)
	for i := 0; i < 201; i++ {
		over = append(over, service.SDWANDataRecordAppendReq{NetworkID: binding.NetworkID, Kind: "flow", Payload: "{}"})
	}
	w = post(&service.SDWANDataRecordBatchReq{Records: over})
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrBadRequest.Code)
	if got := countRecords(); got != 0 {
		t.Fatalf("超条数上限不应写入任何记录，实际 %d 条", got)
	}

	// 载荷总量超过 1 MiB（5 × 256 KiB）。
	chunk := strings.Repeat("x", 256<<10)
	oversized := make([]service.SDWANDataRecordAppendReq, 0, 5)
	for i := 0; i < 5; i++ {
		oversized = append(oversized, service.SDWANDataRecordAppendReq{NetworkID: binding.NetworkID, Kind: "flow", Payload: chunk})
	}
	w = post(&service.SDWANDataRecordBatchReq{Records: oversized})
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrBadRequest.Code)
	if got := countRecords(); got != 0 {
		t.Fatalf("超载荷总量不应写入任何记录，实际 %d 条", got)
	}

	// 部分记录非法（第 2 条 kind 为空）：整体拒绝且不写入任何记录。
	w = post(&service.SDWANDataRecordBatchReq{Records: []service.SDWANDataRecordAppendReq{
		{NetworkID: binding.NetworkID, Kind: "flow", Payload: "{}"},
		{NetworkID: binding.NetworkID, Kind: "", Payload: "{}"},
	}})
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrBadRequest.Code)
	if got := countRecords(); got != 0 {
		t.Fatalf("部分非法不应写入任何记录，实际 %d 条", got)
	}

	// 未绑定网络：整体拒绝。
	w = post(&service.SDWANDataRecordBatchReq{Records: []service.SDWANDataRecordAppendReq{
		{NetworkID: binding.NetworkID, Kind: "flow", Payload: "{}"},
		{NetworkID: 444, Kind: "flow", Payload: "{}"},
	}})
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrNodeNetworkNotFound.Code)
	if got := countRecords(); got != 0 {
		t.Fatalf("未绑定网络不应写入任何记录，实际 %d 条", got)
	}

	// 成功批量写入：逐条回传标识与哈希，落库租户/节点正确。
	w = post(&service.SDWANDataRecordBatchReq{Records: []service.SDWANDataRecordAppendReq{
		{NetworkID: binding.NetworkID, Kind: "flow", Payload: `{"bytes":1024}`},
		{NetworkID: binding.NetworkID, Kind: "dns", Payload: `{"q":"example.com"}`},
	}})
	if w.Code != http.StatusOK {
		t.Fatalf("批量上报期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var resp service.SDWANDataRecordBatchResp
	if err := json.Unmarshal(decodeAPIEnvelope(t, w).Data, &resp); err != nil {
		t.Fatalf("解析批量响应失败: %v", err)
	}
	if resp.Count != 2 || len(resp.Records) != 2 {
		t.Fatalf("批量响应条数异常: %+v", resp)
	}
	for i, item := range resp.Records {
		if item.ID == 0 || len(item.Hash) != 64 {
			t.Fatalf("第 %d 条回执异常: %+v", i+1, item)
		}
	}

	var rows []entity.SDWANDataRecord
	if err := db.Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("查询数据记录失败: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("期望落库 2 条，实际 %d", len(rows))
	}
	wantHash := make(map[uint64]string, len(resp.Records))
	for _, item := range resp.Records {
		wantHash[item.ID] = item.Hash
	}
	for _, row := range rows {
		if row.TenantID != 1 || row.NodeID != node.ID || row.NetworkID != binding.NetworkID {
			t.Fatalf("批量记录归属异常: %+v", row)
		}
		if len(row.Hash) != 64 {
			t.Fatalf("批量记录哈希长度异常: %+v", row)
		}
		if row.Hash != wantHash[row.ID] {
			t.Fatalf("落库哈希与回执不一致: id=%d", row.ID)
		}
	}
}

// TestSDWANAdminSessionIsolation 验证管理侧会话列表/详情按租户隔离。
func TestSDWANAdminSessionIsolation(t *testing.T) {
	svc, db := newAPITestService(t, true)
	own := seedAPISession(t, db, 1, 1001, 9001, "own-key", "active", time.Now().Add(time.Hour))
	other := seedAPISession(t, db, 2, 2001, 9002, "other-key", "active", time.Now().Add(time.Hour))
	engine := adminProbe(t, svc, 1, 7)

	w := doAdminRequest(t, engine, http.MethodGet, "/sessions?page=1&pageSize=10", "")
	list, total := decodeAdminPage[entity.SDWANSession](t, w)
	if total != 1 || len(list) != 1 || list[0].ID != own.ID {
		t.Fatalf("期望仅返回本租户 1 条，实际 total=%d len=%d body=%s", total, len(list), w.Body.String())
	}

	w = doAdminRequest(t, engine, http.MethodGet, sessionPath("", own.ID), "")
	if w.Code != http.StatusOK {
		t.Fatalf("查询本租户会话期望 200，实际 %d: %s", w.Code, w.Body.String())
	}

	w = doAdminRequest(t, engine, http.MethodGet, sessionPath("", other.ID), "")
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrSessionNotFound.Code)
}

// TestSDWANAdminSessionKick 验证强制下线：状态迁移、重复操作与跨租户拒绝。
func TestSDWANAdminSessionKick(t *testing.T) {
	svc, db := newAPITestService(t, true)
	sess := seedAPISession(t, db, 1, 1001, 9001, "kick-key", "active", time.Now().Add(time.Hour))
	otherTenant := seedAPISession(t, db, 2, 2001, 9002, "other-kick", "active", time.Now().Add(time.Hour))
	engine := adminProbe(t, svc, 1, 9)

	w := doAdminRequest(t, engine, http.MethodPost, sessionPath("/kick", sess.ID), "")
	if w.Code != http.StatusOK {
		t.Fatalf("强制下线期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var kicked entity.SDWANSession
	if err := json.Unmarshal(decodeAPIEnvelope(t, w).Data, &kicked); err != nil {
		t.Fatalf("解析下线结果失败: %v", err)
	}
	if kicked.Status != "revoked" || kicked.ReclaimedAt == nil {
		t.Fatalf("下线后状态异常: %+v", kicked)
	}
	var stored entity.SDWANSession
	if err := db.First(&stored, sess.ID).Error; err != nil {
		t.Fatalf("查询会话失败: %v", err)
	}
	if stored.Status != "revoked" || stored.ReclaimedAt == nil {
		t.Fatalf("数据库状态未更新: %+v", stored)
	}

	// 重复强制下线：状态不允许。
	w = doAdminRequest(t, engine, http.MethodPost, sessionPath("/kick", sess.ID), "")
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrInvalidStatus.Code)

	// 跨租户：视作会话不存在。
	w = doAdminRequest(t, engine, http.MethodPost, sessionPath("/kick", otherTenant.ID), "")
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrSessionNotFound.Code)
}

// TestSDWANAdminSessionReclaim 验证过期会话回收与生存期宽限。
func TestSDWANAdminSessionReclaim(t *testing.T) {
	svc, db := newAPITestService(t, true)
	past := time.Now().UTC().Add(-time.Hour)
	ready := seedAPISession(t, db, 1, 1001, 9001, "reclaim-direct", "expired", past)
	grace := seedAPISession(t, db, 1, 1002, 9001, "reclaim-grace", "expired", past)
	// 生存期 2 小时：到期 1 小时 + 宽限 2 小时仍在未来，本轮应跳过。
	if err := db.Model(&entity.SDWANSession{}).Where("id = ?", grace.ID).Update("survival_sec", 7200).Error; err != nil {
		t.Fatalf("设置生存期失败: %v", err)
	}
	otherTenant := seedAPISession(t, db, 2, 2001, 9002, "reclaim-other", "expired", past)
	engine := adminProbe(t, svc, 1, 9)

	w := doAdminRequest(t, engine, http.MethodPost, "/sessions/reclaim", "")
	if w.Code != http.StatusOK {
		t.Fatalf("回期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			Reclaimed int64 `json:"reclaimed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析回收结果失败: %v", err)
	}
	if body.Code != 0 || body.Data.Reclaimed != 1 {
		t.Fatalf("期望回收 1 条，实际 code=%d reclaimed=%d: %s", body.Code, body.Data.Reclaimed, w.Body.String())
	}

	statusOf := func(id uint64) string {
		var row entity.SDWANSession
		if err := db.First(&row, id).Error; err != nil {
			t.Fatalf("查询会话 %d 失败: %v", id, err)
		}
		return row.Status
	}
	if got := statusOf(ready.ID); got != "reclaimed" {
		t.Fatalf("应回收的会话状态为 %s", got)
	}
	if got := statusOf(grace.ID); got != "expired" {
		t.Fatalf("宽限期内的会话不应回收，实际 %s", got)
	}
	if got := statusOf(otherTenant.ID); got != "expired" {
		t.Fatalf("其他租户的会话不应回收，实际 %s", got)
	}
}

// TestSDWANAdminSessionTrace 验证按会话 ID 查询 trace，并保持租户隔离。
func TestSDWANAdminSessionTrace(t *testing.T) {
	svc, db := newAPITestService(t, true)
	sess := seedAPISession(t, db, 1, 1001, 9001, "trace-key", "active", time.Now().Add(time.Hour))
	ctx := context.Background()
	traceID := strconv.FormatUint(sess.ID, 10)
	if _, err := svc.AppendSDWANTrace(ctx, &service.SDWANTraceEntry{
		TenantID: 1, TraceID: traceID, Stage: "session", Decision: "allow",
		Subject: "tester", Detail: "会话创建",
	}); err != nil {
		t.Fatalf("写入本租户 trace 失败: %v", err)
	}
	if _, err := svc.AppendSDWANTrace(ctx, &service.SDWANTraceEntry{
		TenantID: 2, TraceID: traceID, Stage: "session", Decision: "allow",
		Subject: "other", Detail: "其他租户记录",
	}); err != nil {
		t.Fatalf("写入其他租户 trace 失败: %v", err)
	}

	engine := adminProbe(t, svc, 1, 9)
	w := doAdminRequest(t, engine, http.MethodGet, sessionPath("/trace", sess.ID)+"?page=1&pageSize=10", "")
	list, total := decodeAdminPage[entity.SDWANTrace](t, w)
	if total != 1 || len(list) != 1 || list[0].Detail != "会话创建" {
		t.Fatalf("会话 trace 查询异常: total=%d list=%+v", total, list)
	}
}

// TestSDWANAdminAuditChain 验证审计链列表、校验通过，以及篡改后校验失败。
func TestSDWANAdminAuditChain(t *testing.T) {
	svc, db := newAPITestService(t, true)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := svc.AppendSDWANTrace(ctx, &service.SDWANTraceEntry{
			TenantID: 1, TraceID: "chain-" + strconv.Itoa(i), Stage: "policy", Decision: "allow",
			Subject: "tester", Detail: fmt.Sprintf("记录-%d", i),
		}); err != nil {
			t.Fatalf("写入审计记录失败: %v", err)
		}
	}
	if _, err := svc.AppendSDWANTrace(ctx, &service.SDWANTraceEntry{
		TenantID: 2, TraceID: "chain-other", Stage: "policy", Decision: "allow",
		Subject: "other", Detail: "其他租户",
	}); err != nil {
		t.Fatalf("写入其他租户审计记录失败: %v", err)
	}

	engine := adminProbe(t, svc, 1, 9)

	w := doAdminRequest(t, engine, http.MethodGet, "/audit/traces?page=1&pageSize=10", "")
	list, total := decodeAdminPage[entity.SDWANTrace](t, w)
	if total != 2 || len(list) != 2 {
		t.Fatalf("审计列表期望 2 条，实际 total=%d len=%d", total, len(list))
	}

	w = doAdminRequest(t, engine, http.MethodPost, "/audit/verify", "")
	if w.Code != http.StatusOK {
		t.Fatalf("校验审计链期望 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var result service.SDWANTraceVerifyResult
	if err := json.Unmarshal(decodeAPIEnvelope(t, w).Data, &result); err != nil {
		t.Fatalf("解析校验结果失败: %v", err)
	}
	if !result.Valid || !result.OK || result.Total != 2 {
		t.Fatalf("校验结果异常: %+v", result)
	}

	// 直接改写明细内容，使重算哈希与存储哈希不一致。
	if err := db.Model(&entity.SDWANTrace{}).Where("id = ?", list[0].ID).Update("detail", "篡改内容").Error; err != nil {
		t.Fatalf("篡改审计记录失败: %v", err)
	}
	w = doAdminRequest(t, engine, http.MethodPost, "/audit/verify", "")
	requireAPIError(t, w, http.StatusBadRequest, errs.ErrTraceChainBroken.Code)

	// 失败响应保持既有错误码，同时在 data 内返回首个断点明细。
	var detail service.SDWANTraceVerifyResult
	if err := json.Unmarshal(decodeAPIEnvelope(t, w).Data, &detail); err != nil {
		t.Fatalf("解析断链明细失败: %v (%s)", err, w.Body.String())
	}
	if detail.Valid || detail.OK || detail.Total != 1 || detail.BrokenSeq != 2 || detail.Reason != "hash_mismatch" {
		t.Fatalf("断链明细异常: %+v", detail)
	}
	if detail.BrokenRecordID != strconv.FormatUint(list[0].ID, 10) || detail.ExpectedHash == detail.ActualHash {
		t.Fatalf("断点定位异常: %+v", detail)
	}
}

// TestSDWANAdminSessionTraceFilters 验证会话 trace 接口透传 stage/decision/
// parentMsgId/msgId 过滤参数，并保持返回字段与租户隔离。
func TestSDWANAdminSessionTraceFilters(t *testing.T) {
	svc, db := newAPITestService(t, true)
	sess := seedAPISession(t, db, 1, 1001, 9001, "trace-filter-key", "active", time.Now().Add(time.Hour))
	ctx := context.Background()
	traceID := strconv.FormatUint(sess.ID, 10)

	appendTrace := func(tenantID uint64, msgID, parentID, stage, decision string) {
		t.Helper()
		if _, err := svc.AppendSDWANTrace(ctx, &service.SDWANTraceEntry{
			TenantID:    tenantID,
			TraceID:     traceID,
			MsgID:       msgID,
			ParentMsgID: parentID,
			Stage:       stage,
			Decision:    decision,
			Subject:     "s-" + msgID,
			Detail:      "d-" + msgID,
		}); err != nil {
			t.Fatalf("写入 trace 失败: %v", err)
		}
	}
	appendTrace(1, "msg-a", "", "session", "allow")
	appendTrace(1, "msg-b", "msg-a", "session", "deny")
	appendTrace(1, "msg-c", "", "policy", "allow")
	appendTrace(2, "msg-x", "", "session", "deny")

	engine := adminProbe(t, svc, 1, 9)
	base := sessionPath("/trace", sess.ID)

	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{name: "all", query: "?page=1&pageSize=20", want: []string{"msg-c", "msg-b", "msg-a"}},
		{name: "stage", query: "?stage=session", want: []string{"msg-b", "msg-a"}},
		{name: "decision", query: "?decision=deny", want: []string{"msg-b"}},
		{name: "parentMsgId", query: "?parentMsgId=msg-a", want: []string{"msg-b"}},
		{name: "msgId", query: "?msgId=msg-a", want: []string{"msg-a"}},
		{name: "combined", query: "?stage=session&decision=allow", want: []string{"msg-a"}},
		{name: "all-sentinel", query: "?stage=all&decision=all", want: []string{"msg-c", "msg-b", "msg-a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doAdminRequest(t, engine, http.MethodGet, base+tc.query, "")
			list, total := decodeAdminPage[entity.SDWANTrace](t, w)
			if int(total) != len(tc.want) || len(list) != len(tc.want) {
				t.Fatalf("过滤结果期望 %d 条，实际 total=%d len=%d", len(tc.want), total, len(list))
			}
			for i, want := range tc.want {
				if list[i].MsgID != want {
					t.Fatalf("第 %d 条消息 ID 期望 %s，实际 %s", i, want, list[i].MsgID)
				}
			}
		})
	}

	// 返回记录必须包含过滤相关字段。
	w := doAdminRequest(t, engine, http.MethodGet, base+"?msgId=msg-b", "")
	list, total := decodeAdminPage[entity.SDWANTrace](t, w)
	if total != 1 || len(list) != 1 {
		t.Fatalf("查询 msg-b 失败: total=%d list=%+v", total, list)
	}
	got := list[0]
	if got.TraceID != traceID || got.MsgID != "msg-b" || got.ParentMsgID != "msg-a" ||
		got.Stage != "session" || got.Decision != "deny" {
		t.Fatalf("返回记录字段缺失: %+v", got)
	}
}

// TestSDWANAdminDataRecordIsolation 验证数据记录列表按租户隔离。
func TestSDWANAdminDataRecordIsolation(t *testing.T) {
	svc, db := newAPITestService(t, true)
	now := time.Now().UTC()
	rows := []entity.SDWANDataRecord{
		{
			BaseLite:   entity.BaseLite{ID: id.Next(), CreateTime: now},
			TenantID:   1,
			NodeID:     1001,
			NetworkID:  9001,
			Kind:       "flow",
			Payload:    `{"bytes":1}`,
			Hash:       strings.Repeat("a", 64),
			OccurredAt: now,
		},
		{
			BaseLite:   entity.BaseLite{ID: id.Next(), CreateTime: now},
			TenantID:   2,
			NodeID:     2001,
			NetworkID:  9002,
			Kind:       "flow",
			Payload:    `{"bytes":2}`,
			Hash:       strings.Repeat("b", 64),
			OccurredAt: now,
		},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatalf("写入数据记录失败: %v", err)
	}

	engine := adminProbe(t, svc, 1, 9)
	w := doAdminRequest(t, engine, http.MethodGet, "/audit/data-records?page=1&pageSize=10", "")
	list, total := decodeAdminPage[entity.SDWANDataRecord](t, w)
	if total != 1 || len(list) != 1 || list[0].TenantID != 1 {
		t.Fatalf("数据记录列表未按租户隔离: total=%d list=%+v", total, list)
	}
}

// TestSDWANAdminSessionAndAuditPerm 验证会话/审计管理权限码的拦截。
func TestSDWANAdminSessionAndAuditPerm(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, perm := range []string{"sdwan:session:kick", "sdwan:audit:verify"} {
		t.Run(perm, func(t *testing.T) {
			r := gin.New()
			r.GET("/probe",
				func(c *gin.Context) { principal.Set(c, &principal.Info{TenantID: 1, UserID: 2}) },
				middleware.Perm(perm),
				func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"code": 0}) },
			)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe", nil))
			if w.Code != http.StatusForbidden {
				t.Fatalf("无 %s 权限期望 403，实际 %d: %s", perm, w.Code, w.Body.String())
			}
		})
	}
}
