package service

// WS3-3a 会话生命周期与链式哈希审计的服务层测试。
// 覆盖：审计链追加/校验/防篡改/软删可见性/租户隔离/并发追加、
// 数据记录上报与入参校验、会话创建/续期/过期/宽限期回收/游标大批量回收/强制下线。

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// mustAppendSDWANTrace 追加一条审计记录并返回落库后的实体行。
func mustAppendSDWANTrace(t *testing.T, svc *Service, tenantID uint64, traceID, detail string) *entity.SDWANTrace {
	t.Helper()
	row, err := svc.AppendSDWANTrace(context.Background(), &SDWANTraceEntry{
		TenantID: tenantID,
		TraceID:  traceID,
		Stage:    "session",
		Decision: "allow",
		Subject:  "test-subject",
		Detail:   detail,
	})
	if err != nil {
		t.Fatalf("追加审计记录失败: %v", err)
	}
	if row == nil {
		t.Fatal("追加审计记录返回为空")
	}
	return row
}

// mustInsertSDWANSessions 直接插入会话行（补全基类字段与唯一会话密钥）。
// 切片元素在调用方与被调方之间共享底层数组，因此调用方可以拿到回填的 ID。
func mustInsertSDWANSessions(t *testing.T, db *gorm.DB, rows []entity.SDWANSession) {
	t.Helper()
	now := time.Now().UTC()
	for i := range rows {
		if rows[i].ID == 0 {
			rows[i].ID = id.Next()
		}
		if rows[i].CreateTime.IsZero() {
			rows[i].CreateTime = now
		}
		if rows[i].UpdateTime == nil {
			rows[i].UpdateTime = &now
		}
		if rows[i].StartedAt.IsZero() {
			rows[i].StartedAt = now
		}
		if rows[i].SessionKey == "" {
			rows[i].SessionKey = newSDWANSessionKey()
		}
	}
	const batch = 50
	for start := 0; start < len(rows); start += batch {
		end := start + batch
		if end > len(rows) {
			end = len(rows)
		}
		batchRows := rows[start:end]
		if err := db.Create(&batchRows).Error; err != nil {
			t.Fatalf("插入会话记录失败: %v", err)
		}
	}
}

// requireSDWANIPReleased 断言某个节点在子网上的虚拟 IP 已释放。
func requireSDWANIPReleased(t *testing.T, db *gorm.DB, subnetID, nodeID uint64) {
	t.Helper()
	active := sdwanCount(t, db, &entity.SDWANIPAllocation{}, "subnet_id = ? AND node_id = ? AND status = ?", subnetID, nodeID, "allocated")
	if active != 0 {
		t.Fatalf("期望虚拟 IP 已释放，仍有 %d 条 allocated 记录", active)
	}
	var row entity.SDWANIPAllocation
	if err := db.Where("subnet_id = ? AND node_id = ?", subnetID, nodeID).Order("id DESC").Take(&row).Error; err != nil {
		t.Fatalf("查询虚拟 IP 分配记录失败: %v", err)
	}
	if row.Status != "released" || row.ReleasedAt == nil || row.ActiveKey != nil {
		t.Fatalf("虚拟 IP 未正确释放: status=%s releasedAt=%v activeKey=%v", row.Status, row.ReleasedAt, row.ActiveKey)
	}
}

// ---------------------------------------------------------------------------
// 审计链
// ---------------------------------------------------------------------------

func TestSDWANAuditTraceAppendAndVerify(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	rows := make([]*entity.SDWANTrace, 0, 5)
	for i := 0; i < 5; i++ {
		rows = append(rows, mustAppendSDWANTrace(t, svc, 1, "trace-main", "detail-"+strconv.Itoa(i)))
	}
	wantPrev := sdwanTraceGenesisHash
	for i, row := range rows {
		if row.Seq != int64(i+1) {
			t.Fatalf("第 %d 条序号期望 %d，实际 %d", i+1, i+1, row.Seq)
		}
		if row.PrevHash != wantPrev {
			t.Fatalf("第 %d 条前驱哈希不匹配: %s != %s", i+1, row.PrevHash, wantPrev)
		}
		if row.MsgID == "" {
			t.Fatalf("第 %d 条缺少消息 ID", i+1)
		}
		if got := sdwanTraceHash(row.PrevHash, row); got != row.Hash {
			t.Fatalf("第 %d 条哈希重算不一致: %s != %s", i+1, got, row.Hash)
		}
		wantPrev = row.Hash
	}

	res, err := svc.VerifySDWANTraceChain(ctx, 1)
	if err != nil {
		t.Fatalf("校验审计链失败: %v", err)
	}
	if res == nil || !res.Valid || !res.OK || res.Total != 5 || res.HeadSeq != 5 || res.HeadHash != rows[4].Hash {
		t.Fatalf("审计链校验结果异常: %+v", res)
	}
	if res.BrokenSeq != 0 || res.BrokenRecordID != "" || res.Reason != "" || res.Message != "" {
		t.Fatalf("完整审计链不应带断点明细: %+v", res)
	}

	list, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{}, p)
	if err != nil {
		t.Fatalf("查询审计链失败: %v", err)
	}
	if total != 5 || len(list) != 5 {
		t.Fatalf("审计列表期望 5 条，实际 total=%d len=%d", total, len(list))
	}
	if list[0].Seq != 5 {
		t.Fatalf("审计列表未按序号倒序，首条 Seq=%d", list[0].Seq)
	}
	if _, n, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{Stage: "session"}, p); err != nil || n != 5 {
		t.Fatalf("按阶段过滤失败: n=%d err=%v", n, err)
	}
	if _, n, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{Decision: "all"}, p); err != nil || n != 5 {
		t.Fatalf("Decision=all 过滤失败: n=%d err=%v", n, err)
	}
	if _, n, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{TraceID: "trace-main"}, p); err != nil || n != 5 {
		t.Fatalf("按追踪标识过滤失败: n=%d err=%v", n, err)
	}
}

func TestSDWANAuditTraceTamperDetection(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()

	rows := make([]*entity.SDWANTrace, 0, 3)
	for i := 0; i < 3; i++ {
		rows = append(rows, mustAppendSDWANTrace(t, svc, 1, "trace-tamper", "d"+strconv.Itoa(i)))
	}
	if err := db.Model(&entity.SDWANTrace{}).Where("id = ?", rows[1].ID).Update("detail", "被篡改").Error; err != nil {
		t.Fatalf("篡改审计记录失败: %v", err)
	}

	res, err := svc.VerifySDWANTraceChain(ctx, 1)
	requireSDWANCode(t, err, errs.ErrTraceChainBroken.Code)
	if res == nil {
		t.Fatal("断链时未返回校验明细")
	}
	if res.Valid || res.OK || res.Total != 1 || res.BrokenSeq != 2 || res.Reason != "hash_mismatch" {
		t.Fatalf("断链结果异常: %+v", res)
	}
	if !strings.Contains(res.Message, "记录哈希不匹配") {
		t.Fatalf("断链说明异常: %+v", res)
	}
	if res.BrokenRecordID != strconv.FormatUint(rows[1].ID, 10) {
		t.Fatalf("断点记录 ID 期望 %d，实际 %q", rows[1].ID, res.BrokenRecordID)
	}
	if res.ExpectedPrevHash != rows[0].Hash || res.ActualPrevHash != rows[1].PrevHash {
		t.Fatalf("断点前驱哈希异常: %+v", res)
	}
	if res.ExpectedHash == "" || res.ExpectedHash == res.ActualHash || res.ActualHash != rows[1].Hash {
		t.Fatalf("断点记录哈希异常: %+v", res)
	}
	if res.HeadSeq != 1 || res.HeadHash != rows[0].Hash {
		t.Fatalf("断链前链头异常: %+v", res)
	}
	// 错误本身也应携带同一份明细，便于不依赖返回值定位断点。
	var broken *SDWANTraceChainBrokenError
	if !errors.As(err, &broken) || broken.Detail() != res {
		t.Fatalf("断链错误未携带校验明细: %v", err)
	}
}

func TestSDWANAuditTraceSeqGap(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()

	rows := make([]*entity.SDWANTrace, 0, 4)
	for i := 0; i < 4; i++ {
		rows = append(rows, mustAppendSDWANTrace(t, svc, 1, "trace-gap", "d"+strconv.Itoa(i)))
	}
	// 硬删除中间行，制造序号缺口。
	if err := db.Unscoped().Where("id = ?", rows[1].ID).Delete(&entity.SDWANTrace{}).Error; err != nil {
		t.Fatalf("硬删除审计记录失败: %v", err)
	}

	res, err := svc.VerifySDWANTraceChain(ctx, 1)
	requireSDWANCode(t, err, errs.ErrTraceChainBroken.Code)
	if res == nil || res.Valid || res.Total != 1 || res.BrokenSeq != 3 || res.Reason != "seq_mismatch" || res.HeadSeq != 1 {
		t.Fatalf("序号缺口结果异常: %+v", res)
	}
	if !strings.Contains(res.Message, "序号不连续") {
		t.Fatalf("序号缺口说明异常: %+v", res)
	}
	if res.BrokenRecordID != strconv.FormatUint(rows[2].ID, 10) {
		t.Fatalf("断点记录 ID 期望 %d，实际 %q", rows[2].ID, res.BrokenRecordID)
	}
	if res.ExpectedPrevHash != rows[0].Hash || res.ActualPrevHash != rows[2].PrevHash {
		t.Fatalf("序号缺口前驱哈希异常: %+v", res)
	}
}

// TestSDWANAuditTraceBrokenReason 覆盖断链原因的细分：创世前驱被改与前驱哈希被改。
func TestSDWANAuditTraceBrokenReason(t *testing.T) {
	t.Run("genesis_mismatch", func(t *testing.T) {
		svc, db := newSDWANNodeTestService(t)
		ctx := context.Background()
		rows := []*entity.SDWANTrace{
			mustAppendSDWANTrace(t, svc, 1, "trace-genesis", "a"),
			mustAppendSDWANTrace(t, svc, 1, "trace-genesis", "b"),
		}
		fake := strings.Repeat("f", 64)
		if err := db.Model(&entity.SDWANTrace{}).Where("id = ?", rows[0].ID).Update("prev_hash", fake).Error; err != nil {
			t.Fatalf("篡改创世前驱哈希失败: %v", err)
		}

		res, err := svc.VerifySDWANTraceChain(ctx, 1)
		requireSDWANCode(t, err, errs.ErrTraceChainBroken.Code)
		if res == nil || res.Valid || res.BrokenSeq != 1 || res.Reason != "genesis_mismatch" {
			t.Fatalf("创世断链结果异常: %+v", res)
		}
		if res.ExpectedPrevHash != sdwanTraceGenesisHash || res.ActualPrevHash != fake {
			t.Fatalf("创世断链前驱哈希异常: %+v", res)
		}
		if res.BrokenRecordID != strconv.FormatUint(rows[0].ID, 10) || res.Total != 0 {
			t.Fatalf("创世断点定位异常: %+v", res)
		}
	})

	t.Run("prev_hash_mismatch", func(t *testing.T) {
		svc, db := newSDWANNodeTestService(t)
		ctx := context.Background()
		rows := []*entity.SDWANTrace{
			mustAppendSDWANTrace(t, svc, 1, "trace-prev", "a"),
			mustAppendSDWANTrace(t, svc, 1, "trace-prev", "b"),
			mustAppendSDWANTrace(t, svc, 1, "trace-prev", "c"),
		}
		fake := strings.Repeat("a", 64)
		if err := db.Model(&entity.SDWANTrace{}).Where("id = ?", rows[1].ID).Update("prev_hash", fake).Error; err != nil {
			t.Fatalf("篡改前驱哈希失败: %v", err)
		}

		res, err := svc.VerifySDWANTraceChain(ctx, 1)
		requireSDWANCode(t, err, errs.ErrTraceChainBroken.Code)
		if res == nil || res.Valid || res.BrokenSeq != 2 || res.Reason != "prev_hash_mismatch" {
			t.Fatalf("前驱断链结果异常: %+v", res)
		}
		if res.ExpectedPrevHash != rows[0].Hash || res.ActualPrevHash != fake {
			t.Fatalf("前驱断链哈希异常: %+v", res)
		}
	})
}

// TestSDWANAuditTraceQueryFilters 覆盖 stage/decision/parentMsgId/msgId 组合过滤
// 与租户隔离，并确认返回记录保留这些字段。
func TestSDWANAuditTraceQueryFilters(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	appendTrace := func(tenantID uint64, msgID, parentID, stage, decision string) *entity.SDWANTrace {
		t.Helper()
		row, err := svc.AppendSDWANTrace(ctx, &SDWANTraceEntry{
			TenantID:    tenantID,
			TraceID:     "100",
			MsgID:       msgID,
			ParentMsgID: parentID,
			Stage:       stage,
			Decision:    decision,
			Subject:     "s-" + msgID,
			Detail:      "d-" + msgID,
		})
		if err != nil {
			t.Fatalf("追加审计记录失败: %v", err)
		}
		return row
	}

	a := appendTrace(1, "msg-a", "", "session", "allow")
	b := appendTrace(1, "msg-b", "msg-a", "session", "deny")
	appendTrace(1, "msg-c", "", "policy", "allow")
	appendTrace(2, "msg-x", "", "session", "deny")

	cases := []struct {
		name string
		q    SDWANTraceQuery
		want []string
	}{
		{name: "all", q: SDWANTraceQuery{}, want: []string{"msg-c", "msg-b", "msg-a"}},
		{name: "stage", q: SDWANTraceQuery{Stage: "session"}, want: []string{"msg-b", "msg-a"}},
		{name: "decision", q: SDWANTraceQuery{Decision: "deny"}, want: []string{"msg-b"}},
		{name: "parentMsgId", q: SDWANTraceQuery{ParentMsgID: a.MsgID}, want: []string{"msg-b"}},
		{name: "msgId", q: SDWANTraceQuery{MsgID: a.MsgID}, want: []string{"msg-a"}},
		{name: "combined", q: SDWANTraceQuery{Stage: "session", Decision: "allow"}, want: []string{"msg-a"}},
		{name: "all-sentinel", q: SDWANTraceQuery{Stage: "all", Decision: "all"}, want: []string{"msg-c", "msg-b", "msg-a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := tc.q
			q.TraceID = "100"
			list, total, err := svc.ListSDWANTraces(ctx, &q, p1)
			if err != nil {
				t.Fatalf("查询审计记录失败: %v", err)
			}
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

	// 返回记录必须携带过滤相关字段，避免序列化时被裁剪。
	list, _, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{TraceID: "100", MsgID: b.MsgID}, p1)
	if err != nil || len(list) != 1 {
		t.Fatalf("查询断点消息失败: len=%d err=%v", len(list), err)
	}
	got := list[0]
	if got.Stage != "session" || got.Decision != "deny" || got.ParentMsgID != a.MsgID ||
		got.TraceID != "100" || got.MsgID != "msg-b" {
		t.Fatalf("返回记录字段缺失: %+v", got)
	}

	// 租户隔离：租户 1 看不到租户 2 的同 TraceID 记录。
	if _, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{TraceID: "100"}, p1); err != nil || total != 3 {
		t.Fatalf("租户 1 期望 3 条: total=%d err=%v", total, err)
	}
	if list2, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{TraceID: "100"}, p2); err != nil || total != 1 || len(list2) != 1 || list2[0].MsgID != "msg-x" {
		t.Fatalf("租户 2 期望仅 msg-x: total=%d list=%+v err=%v", total, list2, err)
	}
}

func TestSDWANAuditTraceSoftDeleteVerification(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	rows := make([]*entity.SDWANTrace, 0, 3)
	for i := 0; i < 3; i++ {
		rows = append(rows, mustAppendSDWANTrace(t, svc, 1, "trace-soft", "d"+strconv.Itoa(i)))
	}
	if err := db.Where("id = ?", rows[1].ID).Delete(&entity.SDWANTrace{}).Error; err != nil {
		t.Fatalf("软删除审计记录失败: %v", err)
	}

	// 软删除行仍参与链式校验，链路不应断裂。
	res, err := svc.VerifySDWANTraceChain(ctx, 1)
	if err != nil {
		t.Fatalf("软删除后校验审计链失败: %v", err)
	}
	if res == nil || !res.OK || res.Total != 3 || res.HeadSeq != 3 {
		t.Fatalf("软删除后审计链结果异常: %+v", res)
	}

	// 管理端默认列表不展示软删除行。
	if _, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{}, p); err != nil || total != 2 {
		t.Fatalf("默认列表期望 2 条: total=%d err=%v", total, err)
	}
	if _, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{MsgID: rows[1].MsgID}, p); err != nil || total != 0 {
		t.Fatalf("软删除行不应出现在列表: total=%d err=%v", total, err)
	}
}

func TestSDWANAuditTraceTenantIsolation(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p1 := sdwanTestPrincipal(1)
	p2 := sdwanTestPrincipal(2)

	first := mustAppendSDWANTrace(t, svc, 1, "t1", "a")
	mustAppendSDWANTrace(t, svc, 1, "t1", "b")
	second := mustAppendSDWANTrace(t, svc, 2, "t2", "c")
	mustAppendSDWANTrace(t, svc, 2, "t2", "d")
	mustAppendSDWANTrace(t, svc, 2, "t2", "e")

	if first.Seq != 1 || first.PrevHash != sdwanTraceGenesisHash {
		t.Fatalf("租户 1 首条链头异常: seq=%d prev=%s", first.Seq, first.PrevHash)
	}
	if second.Seq != 1 || second.PrevHash != sdwanTraceGenesisHash {
		t.Fatalf("租户 2 首条链头异常: seq=%d prev=%s", second.Seq, second.PrevHash)
	}
	if res, err := svc.VerifySDWANTraceChain(ctx, 1); err != nil || res == nil || !res.OK || res.Total != 2 {
		t.Fatalf("租户 1 校验异常: res=%+v err=%v", res, err)
	}
	if res, err := svc.VerifySDWANTraceChain(ctx, 2); err != nil || res == nil || !res.OK || res.Total != 3 {
		t.Fatalf("租户 2 校验异常: res=%+v err=%v", res, err)
	}
	if _, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{}, p1); err != nil || total != 2 {
		t.Fatalf("租户 1 列表期望 2 条: total=%d err=%v", total, err)
	}
	if _, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{}, p2); err != nil || total != 3 {
		t.Fatalf("租户 2 列表期望 3 条: total=%d err=%v", total, err)
	}
}

func TestSDWANAuditTraceConcurrentAppend(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	const workers, perWorker = 8, 5
	var wg sync.WaitGroup
	errCh := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if _, err := svc.AppendSDWANTrace(ctx, &SDWANTraceEntry{
					TenantID: 1,
					TraceID:  "trace-concurrent",
					Stage:    "session",
					Decision: "allow",
					Subject:  "worker-" + strconv.Itoa(w),
					Detail:   "i-" + strconv.Itoa(i),
				}); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("并发追加审计记录失败: %v", err)
	}

	res, err := svc.VerifySDWANTraceChain(ctx, 1)
	if err != nil {
		t.Fatalf("并发后校验审计链失败: %v", err)
	}
	if res == nil || !res.OK || res.Total != workers*perWorker {
		t.Fatalf("并发审计链结果异常: %+v", res)
	}

	list, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{PageSize: 200}, p)
	if err != nil || total != int64(workers*perWorker) || len(list) != workers*perWorker {
		t.Fatalf("并发审计列表异常: total=%d len=%d err=%v", total, len(list), err)
	}
	// 列表按 seq 倒序，逐条校验序号连续无分叉。
	for i, row := range list {
		if row.Seq != int64(len(list)-i) {
			t.Fatalf("并发审计序号不连续: 第 %d 条 seq=%d", i, row.Seq)
		}
	}
}

func TestSDWANAuditTraceValidation(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()

	cases := []struct {
		name    string
		entry   *SDWANTraceEntry
		message string
	}{
		{"空记录", nil, "审计记录不能为空"},
		{"缺少租户", &SDWANTraceEntry{Stage: "session"}, "审计记录缺少租户"},
		{"空阶段", &SDWANTraceEntry{TenantID: 1}, "审计阶段不能为空"},
		{"主体超长", &SDWANTraceEntry{TenantID: 1, Stage: "session", Subject: strings.Repeat("s", 256)}, "审计主体不能超过 255 字符"},
		{"追踪标识超长", &SDWANTraceEntry{TenantID: 1, Stage: "session", TraceID: strings.Repeat("t", 65)}, "追踪标识不能超过 64 字符"},
	}
	for _, c := range cases {
		_, err := svc.AppendSDWANTrace(ctx, c.entry)
		if err == nil {
			t.Fatalf("用例 %s 期望失败，实际成功", c.name)
		}
		requireSDWANCode(t, err, errs.ErrBadRequest.Code)
		requireSDWANMessage(t, err, c.message)
	}

	// 显式消息 ID 重复时直接返回数据已存在，而不是重试。
	first := &SDWANTraceEntry{TenantID: 1, MsgID: "dup-msg-fixed", Stage: "session", Subject: "dup", Decision: "allow"}
	if _, err := svc.AppendSDWANTrace(ctx, first); err != nil {
		t.Fatalf("首次写入显式消息记录失败: %v", err)
	}
	_, err := svc.AppendSDWANTrace(ctx, &SDWANTraceEntry{TenantID: 1, MsgID: "dup-msg-fixed", Stage: "session", Subject: "dup", Decision: "allow"})
	requireSDWANCode(t, err, errs.ErrDuplicate.Code)
}

// ---------------------------------------------------------------------------
// 数据记录
// ---------------------------------------------------------------------------

func TestSDWANAuditDataRecordAppendAndList(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	net, _, node, _, _ := mustCreateApprovedSDWANNode(t, svc, db, p, "sn-dr-1", "10.51.0.0/24")
	agent := &principal.AgentInfo{TenantID: p.TenantID, NodeID: node.ID}

	flow, err := svc.AppendSDWANDataRecord(ctx, &SDWANDataRecordAppendReq{
		NetworkID: net.ID, Kind: "flow", Payload: `{"bytes":128}`,
	}, agent)
	if err != nil {
		t.Fatalf("上报数据记录失败: %v", err)
	}
	if flow.Hash != sdwanDataRecordHash(flow) {
		t.Fatalf("数据记录哈希重算不一致: %s != %s", sdwanDataRecordHash(flow), flow.Hash)
	}
	var stored entity.SDWANDataRecord
	if err := db.Where("id = ?", flow.ID).Take(&stored).Error; err != nil {
		t.Fatalf("回读数据记录失败: %v", err)
	}
	if stored.Hash != flow.Hash {
		t.Fatalf("落库哈希与返回值不一致")
	}
	if _, err := svc.AppendSDWANDataRecord(ctx, &SDWANDataRecordAppendReq{
		NetworkID: net.ID, Kind: "dns", Payload: "a.example",
	}, agent); err != nil {
		t.Fatalf("上报第二条数据记录失败: %v", err)
	}

	if list, total, err := svc.ListSDWANDataRecords(ctx, &SDWANDataRecordQuery{}, p); err != nil || total != 2 || len(list) != 2 {
		t.Fatalf("数据记录列表期望 2 条: total=%d len=%d err=%v", total, len(list), err)
	}
	if _, total, err := svc.ListSDWANDataRecords(ctx, &SDWANDataRecordQuery{Kind: "flow"}, p); err != nil || total != 1 {
		t.Fatalf("按类型过滤失败: total=%d err=%v", total, err)
	}
	if _, total, err := svc.ListSDWANDataRecords(ctx, &SDWANDataRecordQuery{}, sdwanTestPrincipal(2)); err != nil || total != 0 {
		t.Fatalf("租户隔离失败: total=%d err=%v", total, err)
	}
}

func TestSDWANAuditDataRecordValidation(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	net, _, node, _, _ := mustCreateApprovedSDWANNode(t, svc, db, p, "sn-dr-val", "10.52.0.0/24")
	other := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("dr-net2", "dr-net2", "10.53.0.0/24"))
	agent := &principal.AgentInfo{TenantID: p.TenantID, NodeID: node.ID}
	base := &SDWANDataRecordAppendReq{NetworkID: net.ID, Kind: "flow", Payload: "ok"}

	cases := []struct {
		name    string
		req     *SDWANDataRecordAppendReq
		info    *principal.AgentInfo
		code    int
		message string
	}{
		{"空主体", base, nil, errs.ErrAgentTokenInvalid.Code, ""},
		{"缺少租户", base, &principal.AgentInfo{NodeID: node.ID}, errs.ErrAgentTokenInvalid.Code, ""},
		{"缺少节点", base, &principal.AgentInfo{TenantID: p.TenantID}, errs.ErrAgentTokenInvalid.Code, ""},
		{"空请求", nil, agent, errs.ErrBadRequest.Code, "请求参数不能为空"},
		{"空类型", &SDWANDataRecordAppendReq{NetworkID: net.ID, Payload: "ok"}, agent, errs.ErrBadRequest.Code, "记录类型不能为空"},
		{"类型超长", &SDWANDataRecordAppendReq{NetworkID: net.ID, Kind: strings.Repeat("k", 33), Payload: "ok"}, agent, errs.ErrBadRequest.Code, "记录类型不能为空"},
		{"载荷超限", &SDWANDataRecordAppendReq{NetworkID: net.ID, Kind: "flow", Payload: strings.Repeat("x", sdwanDataRecordMaxPayload+1)}, agent, errs.ErrBadRequest.Code, "数据载荷超过 256 KiB"},
		{"缺少网络", &SDWANDataRecordAppendReq{Kind: "flow", Payload: "ok"}, agent, errs.ErrBadRequest.Code, "缺少虚拟网络 ID"},
		{"未绑定网络", &SDWANDataRecordAppendReq{NetworkID: other.ID, Kind: "flow", Payload: "ok"}, agent, errs.ErrNodeNetworkNotFound.Code, ""},
	}
	for _, c := range cases {
		_, err := svc.AppendSDWANDataRecord(ctx, c.req, c.info)
		if err == nil {
			t.Fatalf("用例 %s 期望失败，实际成功", c.name)
		}
		requireSDWANCode(t, err, c.code)
		if c.message != "" {
			requireSDWANMessage(t, err, c.message)
		}
	}
}

// ---------------------------------------------------------------------------
// 会话生命周期
// ---------------------------------------------------------------------------

func TestSDWANSessionCreateAndRenew(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	net, sub, node, _, _ := mustCreateApprovedSDWANNode(t, svc, db, p, "sn-sess-1", "10.61.0.0/24")
	agent := &principal.AgentInfo{TenantID: p.TenantID, NodeID: node.ID}

	sess, err := svc.CreateSDWANSession(ctx, &SDWANSessionCreateReq{
		NetworkID: net.ID, SubnetID: sub.ID, Name: "访问会话",
	}, agent)
	if err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}
	if sess.Status != sdwanSessionStatusActive || !sess.IsolationOk || sess.VirtualIP == "" {
		t.Fatalf("会话初始状态异常: status=%s isolation=%v vip=%q", sess.Status, sess.IsolationOk, sess.VirtualIP)
	}
	if sess.SurvivalSec != sdwanSessionDefaultSurvival {
		t.Fatalf("默认宽限期期望 %d，实际 %d", sdwanSessionDefaultSurvival, sess.SurvivalSec)
	}
	if got := int(sess.ExpiresAt.Sub(sess.StartedAt) / time.Second); got != sdwanSessionDefaultTTL {
		t.Fatalf("默认有效期期望 %d 秒，实际 %d 秒", sdwanSessionDefaultTTL, got)
	}
	var alloc entity.SDWANIPAllocation
	if err := db.Where("subnet_id = ? AND node_id = ? AND status = ?", sub.ID, node.ID, "allocated").Take(&alloc).Error; err != nil {
		t.Fatalf("查询虚拟 IP 分配失败: %v", err)
	}
	if alloc.IP != sess.VirtualIP {
		t.Fatalf("会话虚拟 IP 与分配记录不一致: %s != %s", sess.VirtualIP, alloc.IP)
	}

	// 续期到 120 秒。
	renewed, err := svc.RenewSDWANSession(ctx, &SDWANSessionRenewReq{SessionKey: sess.SessionKey, TTLSeconds: 120}, agent)
	if err != nil {
		t.Fatalf("续期会话失败: %v", err)
	}
	if renewed.RenewedAt == nil {
		t.Fatal("续期后缺少续期时间")
	}
	if left := time.Until(renewed.ExpiresAt); left < 110*time.Second || left > 130*time.Second {
		t.Fatalf("续期有效期异常，剩余 %v", left)
	}

	_, err = svc.RenewSDWANSession(ctx, &SDWANSessionRenewReq{SessionKey: "not-exist"}, agent)
	if err == nil {
		t.Fatal("错误密钥续期应失败")
	}
	requireSDWANCode(t, err, errs.ErrSessionNotFound.Code)

	wrongNode := &principal.AgentInfo{TenantID: p.TenantID, NodeID: node.ID + 1}
	_, err = svc.RenewSDWANSession(ctx, &SDWANSessionRenewReq{SessionKey: sess.SessionKey}, wrongNode)
	if err == nil {
		t.Fatal("其他节点续期应失败")
	}
	requireSDWANCode(t, err, errs.ErrSessionNotFound.Code)

	_, err = svc.RenewSDWANSession(ctx, &SDWANSessionRenewReq{SessionKey: sess.SessionKey, TTLSeconds: 30}, agent)
	if err == nil {
		t.Fatal("非法续期有效期应失败")
	}
	requireSDWANCode(t, err, errs.ErrBadRequest.Code)

	// 创建 + 成功续期各产生一条 trace，且 TraceID 与会话 ID 关联。
	list, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{TraceID: strconv.FormatUint(sess.ID, 10)}, p)
	if err != nil {
		t.Fatalf("查询会话追踪失败: %v", err)
	}
	if total != 2 || len(list) != 2 {
		t.Fatalf("会话追踪期望 2 条: total=%d len=%d", total, len(list))
	}
	if !strings.HasPrefix(list[0].Detail, "会话续期") || !strings.HasPrefix(list[1].Detail, "会话创建") {
		t.Fatalf("会话追踪内容异常: %+v", list)
	}
	// 同一会话的消息在审计链内自动串联：创建为首条（无父消息），续期指向创建。
	if list[1].ParentMsgID != "" {
		t.Fatalf("首条会话审计不应有父消息，实际 %q", list[1].ParentMsgID)
	}
	if list[0].ParentMsgID != list[1].MsgID {
		t.Fatalf("续期审计的父消息应为创建审计: parent=%q createMsg=%q", list[0].ParentMsgID, list[1].MsgID)
	}

	// parentMsgId 过滤只返回直接子消息。
	children, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{ParentMsgID: list[1].MsgID}, p)
	if err != nil {
		t.Fatalf("按父消息查询审计失败: %v", err)
	}
	if total != 1 || len(children) != 1 || children[0].MsgID != list[0].MsgID {
		t.Fatalf("按父消息查询期望仅续期记录: total=%d children=%+v", total, children)
	}

	// 会话生命周期产生的链仍需通过完整性校验。
	if res, err := svc.VerifySDWANTraceChain(ctx, p.TenantID); err != nil || res == nil || !res.OK {
		t.Fatalf("会话审计链校验失败: res=%+v err=%v", res, err)
	}
}

func TestSDWANSessionCreateValidation(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	net, _, node, _, _ := mustCreateApprovedSDWANNode(t, svc, db, p, "sn-sess-val", "10.62.0.0/24")
	other := mustCreateSDWANNetwork(t, svc, p, simpleSDWANNetworkReq("sess-val-net2", "sess-val-net2", "10.63.0.0/24"))
	agent := &principal.AgentInfo{TenantID: p.TenantID, NodeID: node.ID}
	base := &SDWANSessionCreateReq{NetworkID: net.ID}

	cases := []struct {
		name    string
		req     *SDWANSessionCreateReq
		info    *principal.AgentInfo
		code    int
		message string
	}{
		{"空主体", base, nil, errs.ErrAgentTokenInvalid.Code, ""},
		{"缺少租户", base, &principal.AgentInfo{NodeID: node.ID}, errs.ErrAgentTokenInvalid.Code, ""},
		{"缺少节点", base, &principal.AgentInfo{TenantID: p.TenantID}, errs.ErrAgentTokenInvalid.Code, ""},
		{"空请求", nil, agent, errs.ErrBadRequest.Code, "请求参数不能为空"},
		{"缺少网络", &SDWANSessionCreateReq{}, agent, errs.ErrBadRequest.Code, "缺少虚拟网络 ID"},
		{"名称超长", &SDWANSessionCreateReq{NetworkID: net.ID, Name: strings.Repeat("n", 129)}, agent, errs.ErrBadRequest.Code, "会话名称不能超过 128 字符"},
		{"配置超限", &SDWANSessionCreateReq{NetworkID: net.ID, Config: strings.Repeat("c", sdwanSessionMaxConfig+1)}, agent, errs.ErrBadRequest.Code, "会话配置超过 64 KiB"},
		{"有效期过小", &SDWANSessionCreateReq{NetworkID: net.ID, TTLSeconds: sdwanSessionMinTTL - 1}, agent, errs.ErrBadRequest.Code, "会话有效期"},
		{"有效期过大", &SDWANSessionCreateReq{NetworkID: net.ID, TTLSeconds: sdwanSessionMaxTTL + 1}, agent, errs.ErrBadRequest.Code, "会话有效期"},
		{"宽限期过大", &SDWANSessionCreateReq{NetworkID: net.ID, SurvivalSec: sdwanSessionMaxSurvival + 1}, agent, errs.ErrBadRequest.Code, "会话存活宽限期"},
		{"未绑定网络", &SDWANSessionCreateReq{NetworkID: other.ID}, agent, errs.ErrNodeNetworkNotFound.Code, ""},
	}
	for _, c := range cases {
		_, err := svc.CreateSDWANSession(ctx, c.req, c.info)
		if err == nil {
			t.Fatalf("用例 %s 期望失败，实际成功", c.name)
		}
		requireSDWANCode(t, err, c.code)
		if c.message != "" {
			requireSDWANMessage(t, err, c.message)
		}
	}
}

func TestSDWANSessionExpireAndReclaim(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	now := time.Now().UTC()

	rows := []entity.SDWANSession{
		// 已到期但仍是 active，等待 Expire 迁移。
		{TenantID: 1, NodeID: 11, Status: sdwanSessionStatusActive, StartedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute), SurvivalSec: 300},
		// 已过期但尚未过了存活宽限期。
		{TenantID: 1, NodeID: 12, Status: sdwanSessionStatusExpired, StartedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-10 * time.Second), SurvivalSec: 300},
		// 其他租户的过期会话，不应被租户 1 回收。
		{TenantID: 2, NodeID: 21, Status: sdwanSessionStatusExpired, StartedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Hour), SurvivalSec: 0},
	}
	mustInsertSDWANSessions(t, db, rows)

	expired, err := svc.ExpireSDWANSessions(ctx, 1)
	if err != nil || expired != 1 {
		t.Fatalf("过期迁移期望 1 条: expired=%d err=%v", expired, err)
	}

	// 过期迁移应留下一条 drop 审计，且明细携带迁移后的状态。
	expireTraces, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{
		TraceID: strconv.FormatUint(rows[0].ID, 10),
		Stage:   "session",
	}, p)
	if err != nil || total != 1 || len(expireTraces) != 1 {
		t.Fatalf("过期审计期望 1 条: total=%d len=%d err=%v", total, len(expireTraces), err)
	}
	if expireTraces[0].Decision != "drop" || !strings.HasPrefix(expireTraces[0].Detail, "会话过期") ||
		!strings.Contains(expireTraces[0].Detail, "status=expired") {
		t.Fatalf("过期审计内容异常: %+v", expireTraces[0])
	}

	// 构造一个已过宽限期且持有虚拟 IP 的会话。
	net, sub, node, _, _ := mustCreateApprovedSDWANNode(t, svc, db, p, "sn-sess-reclaim", "10.64.0.0/24")
	if _, err := svc.IPAM.Allocate(ctx, p.TenantID, net.ID, sub.ID, node.ID); err != nil {
		t.Fatalf("预分配虚拟 IP 失败: %v", err)
	}
	graceRows := []entity.SDWANSession{
		{TenantID: 1, NodeID: node.ID, NetworkID: net.ID, SubnetID: sub.ID, Status: sdwanSessionStatusExpired, StartedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Hour), SurvivalSec: 0},
	}
	mustInsertSDWANSessions(t, db, graceRows)

	reclaimed, err := svc.ReclaimSDWANSessions(ctx, 1)
	if err != nil {
		t.Fatalf("回收会话失败: %v", err)
	}
	if reclaimed != 1 {
		t.Fatalf("回收期望 1 条，实际 %d", reclaimed)
	}

	var got entity.SDWANSession
	if err := db.Where("id = ?", graceRows[0].ID).Take(&got).Error; err != nil {
		t.Fatalf("回读回收会话失败: %v", err)
	}
	if got.Status != sdwanSessionStatusReclaimed || got.ReclaimedAt == nil {
		t.Fatalf("会话未被标记回收: status=%s reclaimedAt=%v", got.Status, got.ReclaimedAt)
	}
	requireSDWANIPReleased(t, db, sub.ID, node.ID)

	// 回收也应留下 drop 审计，并记录回收后的状态。
	reclaimTraces, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{
		TraceID: strconv.FormatUint(graceRows[0].ID, 10),
	}, p)
	if err != nil || total != 1 || len(reclaimTraces) != 1 {
		t.Fatalf("回收审计期望 1 条: total=%d len=%d err=%v", total, len(reclaimTraces), err)
	}
	if reclaimTraces[0].Decision != "drop" || !strings.HasPrefix(reclaimTraces[0].Detail, "会话回收") ||
		!strings.Contains(reclaimTraces[0].Detail, "status=reclaimed") {
		t.Fatalf("回收审计内容异常: %+v", reclaimTraces[0])
	}

	var other entity.SDWANSession
	if err := db.Where("id = ?", rows[2].ID).Take(&other).Error; err != nil {
		t.Fatalf("回读其他租户会话失败: %v", err)
	}
	if other.Status != sdwanSessionStatusExpired {
		t.Fatalf("其他租户会话不应被回收: status=%s", other.Status)
	}
}

func TestSDWANSessionReclaimCursorLargeBatch(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	expiry := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)

	total := sdwanSessionReclaimBatch + 1
	rows := make([]entity.SDWANSession, total)
	for i := range rows {
		rows[i] = entity.SDWANSession{
			TenantID:    1,
			NodeID:      uint64(1000 + i),
			Status:      sdwanSessionStatusExpired,
			StartedAt:   expiry.Add(-time.Hour),
			ExpiresAt:   expiry, // 全部相同，验证 (expires_at, id) 游标
			SurvivalSec: 0,
		}
	}
	mustInsertSDWANSessions(t, db, rows)

	reclaimed, err := svc.ReclaimSDWANSessions(ctx, 1)
	if err != nil {
		t.Fatalf("大批量回收失败: %v", err)
	}
	if reclaimed != int64(total) {
		t.Fatalf("大批量回收期望 %d 条，实际 %d", total, reclaimed)
	}
	if left := sdwanCount(t, db, &entity.SDWANSession{}, "tenant_id = ? AND status = ?", 1, sdwanSessionStatusExpired); left != 0 {
		t.Fatalf("回收后仍有 %d 条 expired 会话", left)
	}
}

func TestSDWANSessionReclaimGraceNotPassedCursor(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	expiry := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Millisecond)

	total := sdwanSessionReclaimBatch + 1
	rows := make([]entity.SDWANSession, total)
	for i := range rows {
		rows[i] = entity.SDWANSession{
			TenantID:    1,
			NodeID:      uint64(2000 + i),
			Status:      sdwanSessionStatusExpired,
			StartedAt:   expiry.Add(-time.Hour),
			ExpiresAt:   expiry,
			SurvivalSec: sdwanSessionMaxSurvival,
		}
	}
	mustInsertSDWANSessions(t, db, rows)

	start := time.Now()
	reclaimed, err := svc.ReclaimSDWANSessions(ctx, 1)
	if err != nil {
		t.Fatalf("宽限期未到回收失败: %v", err)
	}
	if reclaimed != 0 {
		t.Fatalf("宽限期未到时不应回收，实际 %d 条", reclaimed)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("宽限期未到的回收耗时异常: %v", elapsed)
	}
}

func TestSDWANSessionKick(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	net, sub, node, _, _ := mustCreateApprovedSDWANNode(t, svc, db, p, "sn-kick", "10.65.0.0/24")
	agent := &principal.AgentInfo{TenantID: p.TenantID, NodeID: node.ID}

	sess, err := svc.CreateSDWANSession(ctx, &SDWANSessionCreateReq{
		NetworkID: net.ID, SubnetID: sub.ID, Name: "待下线会话",
	}, agent)
	if err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}
	if _, err := svc.GetSDWANSession(ctx, sess.ID, p); err != nil {
		t.Fatalf("查询会话失败: %v", err)
	}

	kicked, err := svc.KickSDWANSession(ctx, sess.ID, p)
	if err != nil {
		t.Fatalf("强制下线失败: %v", err)
	}
	if kicked.Status != sdwanSessionStatusRevoked || kicked.ReclaimedAt == nil {
		t.Fatalf("强制下线后状态异常: status=%s reclaimedAt=%v", kicked.Status, kicked.ReclaimedAt)
	}
	requireSDWANIPReleased(t, db, sub.ID, node.ID)

	// 再次强制下线应因状态不允许而失败。
	_, err = svc.KickSDWANSession(ctx, sess.ID, p)
	if err == nil {
		t.Fatal("重复下线应失败")
	}
	requireSDWANCode(t, err, errs.ErrInvalidStatus.Code)

	// 跨租户不可见。
	_, err = svc.GetSDWANSession(ctx, sess.ID, sdwanTestPrincipal(2))
	if err == nil {
		t.Fatal("跨租户查询会话应失败")
	}
	requireSDWANCode(t, err, errs.ErrSessionNotFound.Code)

	// 会话追踪应包含创建与强制下线两条，后者为 deny。
	list, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{TraceID: strconv.FormatUint(sess.ID, 10)}, p)
	if err != nil || total != 2 || len(list) != 2 {
		t.Fatalf("会话追踪期望 2 条: total=%d len=%d err=%v", total, len(list), err)
	}
	if list[0].Decision != "deny" || !strings.Contains(list[0].Detail, "会话被强制下线") {
		t.Fatalf("强制下线追踪异常: %+v", list[0])
	}
	if !strings.Contains(list[0].Detail, "status=revoked") {
		t.Fatalf("强制下线追踪应包含迁移后状态: %+v", list[0])
	}
	if list[0].ParentMsgID != list[1].MsgID {
		t.Fatalf("强制下线的父消息应为创建消息: parent=%q createMsg=%q", list[0].ParentMsgID, list[1].MsgID)
	}

	// 列表按状态过滤。
	if _, total, err := svc.ListSDWANSessions(ctx, &SDWANSessionQuery{Status: sdwanSessionStatusRevoked}, p); err != nil || total != 1 {
		t.Fatalf("revoked 会话列表期望 1 条: total=%d err=%v", total, err)
	}
}

func TestSDWANSessionRenewExpired(t *testing.T) {
	svc, db := newSDWANNodeTestService(t)
	ctx := context.Background()
	now := time.Now().UTC()

	rows := []entity.SDWANSession{
		{TenantID: 1, NodeID: 42, Status: sdwanSessionStatusActive, StartedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute)},
	}
	mustInsertSDWANSessions(t, db, rows)

	info := &principal.AgentInfo{TenantID: 1, NodeID: 42}
	_, err := svc.RenewSDWANSession(ctx, &SDWANSessionRenewReq{SessionKey: rows[0].SessionKey}, info)
	if err == nil {
		t.Fatal("过期会话续期应失败")
	}
	requireSDWANCode(t, err, errs.ErrSessionExpired.Code)

	var got entity.SDWANSession
	if err := db.Where("id = ?", rows[0].ID).Take(&got).Error; err != nil {
		t.Fatalf("回读过期会话失败: %v", err)
	}
	if got.Status != sdwanSessionStatusExpired {
		t.Fatalf("续期失败后会话应标记 expired，实际 %s", got.Status)
	}

	// 续期时发现已过期也要留下 drop 审计。
	expiredTraces, total, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{
		TraceID: strconv.FormatUint(rows[0].ID, 10),
	}, sdwanTestPrincipal(1))
	if err != nil || total != 1 || len(expiredTraces) != 1 {
		t.Fatalf("续期过期审计期望 1 条: total=%d len=%d err=%v", total, len(expiredTraces), err)
	}
	if expiredTraces[0].Decision != "drop" ||
		!strings.HasPrefix(expiredTraces[0].Detail, "续期时发现会话已过期") ||
		!strings.Contains(expiredTraces[0].Detail, "status=expired") {
		t.Fatalf("续期过期审计内容异常: %+v", expiredTraces[0])
	}

	// 跨租户续期不可见。
	rows2 := []entity.SDWANSession{
		{TenantID: 1, NodeID: 42, Status: sdwanSessionStatusActive, StartedAt: now, ExpiresAt: now.Add(time.Hour)},
	}
	mustInsertSDWANSessions(t, db, rows2)
	_, err = svc.RenewSDWANSession(ctx, &SDWANSessionRenewReq{SessionKey: rows2[0].SessionKey}, &principal.AgentInfo{TenantID: 2, NodeID: 42})
	if err == nil {
		t.Fatal("跨租户续期应失败")
	}
	requireSDWANCode(t, err, errs.ErrSessionNotFound.Code)
}

// TestSDWANPrivacyMaskIPs 验证审计详情按配置脱敏（指标 22）。
func TestSDWANPrivacyMaskIPs(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)
	mustAppendSDWANTrace(t, svc, 1, "trace-mask", "src=10.88.0.3 dst=10.88.0.4 port=443")

	list, _, err := svc.ListSDWANTraces(ctx, &SDWANTraceQuery{}, p)
	if err != nil || len(list) == 0 {
		t.Fatalf("查询审计失败: %v", err)
	}
	if !strings.Contains(list[0].Detail, "10.88.0.3") {
		t.Fatalf("默认不应脱敏: %s", list[0].Detail)
	}

	svc.Cfg.SDWAN.PrivacyMask = true
	list, _, err = svc.ListSDWANTraces(ctx, &SDWANTraceQuery{}, p)
	if err != nil || len(list) == 0 {
		t.Fatalf("查询审计失败: %v", err)
	}
	if strings.Contains(list[0].Detail, "10.88.0.3") || strings.Contains(list[0].Detail, "10.88.0.4") {
		t.Fatalf("开启隐私保护后 IP 应被脱敏: %s", list[0].Detail)
	}
	if !strings.Contains(list[0].Detail, "10.88.0.x") {
		t.Fatalf("脱敏格式不符合预期: %s", list[0].Detail)
	}
	if got := sdwanMaskIPs("version 1.2.3 not-ip 999.1.1.1"); got != "version 1.2.3 not-ip 999.1.1.1" {
		t.Fatalf("非 IPv4 文本不应被改写: %s", got)
	}
}
