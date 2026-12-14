package service

// 本文件覆盖 WS3 的链式哈希审计：
//   - AppendSDWANTrace 在租户内追加一条链路记录，Hash = SM3(PrevHash || Canonical)，
//     形成不可篡改的追加链；
//   - VerifySDWANTraceChain 从创世哈希开始重算整条链，任何缺口或篡改都会断链；
//   - AppendSDWANDataRecord 以内容哈希防篡改保存节点上报的数据记录；
//   - AppendSDWANDataRecords 批量上报，单请求内全有或全无，受条数与总载荷上限约束。
//
// 并发与一致性设计：
//   - 进程内按租户使用 keyed mutex 串行化追加，避免同一实例内的链分叉；
//   - 数据库层 (tenant_id, seq) 唯一索引兜底跨实例并发，冲突时重读链尾重试；
//   - 严格按 seq 连续性校验，软删除的记录也参与链（Unscoped 读取），
//     因此删除审计记录本身就会被检出。
//
// 时间精度：GORM/MySQL DATETIME(3) 只保留毫秒，OccurredAt 统一截断到毫秒，
// 且哈希只取 UnixMilli()，保证落库回读后重算结果一致。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tjfoc/gmsm/sm3"
	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

const (
	// sdwanTraceGenesisHash 链首的前驱哈希（64 个 0）。
	sdwanTraceGenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"
	// sdwanTraceAppendRetries 追加时遇到唯一键冲突的最大尝试次数。
	sdwanTraceAppendRetries = 5
	// sdwanTraceVerifyBatch 校验时单批读取条数。
	sdwanTraceVerifyBatch = 1000
	// sdwanDataRecordMaxPayload 单条数据记录载荷上限（256 KiB）。
	sdwanDataRecordMaxPayload = 256 << 10
	// sdwanDataRecordBatchMaxRecords 单次批量上报的最大记录条数。
	sdwanDataRecordBatchMaxRecords = 200
	// sdwanDataRecordBatchMaxBytes 单次批量上报的载荷总字节上限（1 MiB）。
	// 与条数上限共同约束单请求体积，避免节点侧积压后一次性打爆内存与数据库。
	sdwanDataRecordBatchMaxBytes = 1 << 20
)

// sdwanTraceLocks 按租户串行化追加；条目只增不减，避免并发窗口内重复加锁。
var sdwanTraceLocks sync.Map // map[uint64]*sync.Mutex

func sdwanTraceLock(tenantID uint64) *sync.Mutex {
	if v, ok := sdwanTraceLocks.Load(tenantID); ok {
		return v.(*sync.Mutex)
	}
	v, _ := sdwanTraceLocks.LoadOrStore(tenantID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// SDWANTraceEntry 是审计链内部写入参数，服务层调用方直接构造。
type SDWANTraceEntry struct {
	TenantID    uint64
	TraceID     string
	MsgID       string // 可选；为空时自动生成 32 位十六进制
	ParentMsgID string
	// LinkParent 为真且 ParentMsgID 为空时，自动把 ParentMsgID 指向同一
	// TraceID 上一条已写入的消息，使同一业务事件（如一次会话的创建/续期/
	// 回收）在审计链内形成可回溯的消息链。调用方显式指定 ParentMsgID 时
	// 始终以其为准。
	LinkParent bool
	NetworkID  uint64
	NodeID     uint64
	Stage      string // enroll|policy|route|session|relay|data
	Decision   string // allow|deny|forward|drop
	Subject    string
	Detail     string
	OccurredAt time.Time // 为零时取当前时间
}

// AppendSDWANTrace 租户内追加一条链式审计记录。
//
// 自动生成的 MsgID 冲突时会重新生成并重试；调用方指定的 MsgID 冲突时
// 直接返回重复错误，避免静默改写调用方语义。
func (s *Service) AppendSDWANTrace(ctx context.Context, entry *SDWANTraceEntry) (*entity.SDWANTrace, error) {
	if entry == nil {
		return nil, errs.Invalid("审计记录不能为空")
	}
	if entry.TenantID == 0 {
		return nil, errs.Invalid("审计记录缺少租户")
	}
	if err := validateSDWANTraceEntry(entry); err != nil {
		return nil, err
	}

	lock := sdwanTraceLock(entry.TenantID)
	lock.Lock()
	defer lock.Unlock()

	var lastErr error
	for attempt := 0; attempt < sdwanTraceAppendRetries; attempt++ {
		row, err := s.appendSDWANTraceOnce(ctx, entry)
		if err == nil {
			return row, nil
		}
		if !isSDWANDuplicateErr(err) {
			return nil, errs.ErrDB.WithErr(err)
		}
		lastErr = err
		if entry.MsgID != "" {
			return nil, errs.ErrDuplicate.WithErr(err)
		}
	}
	return nil, errs.ErrDB.WithErr(lastErr)
}

func (s *Service) appendSDWANTraceOnce(ctx context.Context, entry *SDWANTraceEntry) (*entity.SDWANTrace, error) {
	now := time.Now().UTC()
	occurred := entry.OccurredAt
	if occurred.IsZero() {
		occurred = now
	}
	row := &entity.SDWANTrace{
		BaseLite: entity.BaseLite{
			ID:         id.Next(),
			CreateTime: now,
		},
		TenantID:    entry.TenantID,
		TraceID:     entry.TraceID,
		MsgID:       entry.MsgID,
		ParentMsgID: entry.ParentMsgID,
		NetworkID:   entry.NetworkID,
		NodeID:      entry.NodeID,
		Stage:       entry.Stage,
		Decision:    entry.Decision,
		Subject:     entry.Subject,
		Detail:      entry.Detail,
		OccurredAt:  occurred.UTC().Truncate(time.Millisecond),
	}
	if row.MsgID == "" {
		row.MsgID = newSDWANTraceMsgID()
	}

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var tail entity.SDWANTrace
		err := tx.Unscoped().
			Where("tenant_id = ?", entry.TenantID).
			Order("seq DESC").
			Limit(1).
			Take(&tail).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			row.Seq = 1
			row.PrevHash = sdwanTraceGenesisHash
		case err != nil:
			return err
		default:
			row.Seq = tail.Seq + 1
			row.PrevHash = tail.Hash
		}
		// 同一 TraceID 的事件串联。查询与 seq 分配在同一事务内完成，
		// 配合进程内按租户锁，保证同一实例内不会出现父消息指向未来记录
		// 或两条消息指向同一父消息。
		if row.ParentMsgID == "" && entry.LinkParent && row.TraceID != "" {
			var prev entity.SDWANTrace
			linkErr := tx.Unscoped().
				Where("tenant_id = ? AND trace_id = ?", entry.TenantID, row.TraceID).
				Order("seq DESC").
				Limit(1).
				Take(&prev).Error
			switch {
			case linkErr == nil:
				row.ParentMsgID = prev.MsgID
			case errors.Is(linkErr, gorm.ErrRecordNotFound):
				// 该 TraceID 的首条消息，没有前驱。
			default:
				return linkErr
			}
		}
		row.Hash = sdwanTraceHash(row.PrevHash, row)
		return tx.Create(row).Error
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

// VerifySDWANTraceChain 从链首重算本租户全部审计记录。
//
// 返回结果始终非空：断链时 Valid=false、BrokenSeq 指向首个异常序号，并给出
// 断点记录 ID、期望/实际前驱哈希与记录哈希以及机器可读的 Reason；同时返回
// 携带该明细的 SDWANTraceChainBrokenError（底层错误码仍为 ErrTraceChainBroken）。
// 空链视为通过（创世哈希）。校验保持单次 O(n) 遍历，遇到第一条断链即停止。
func (s *Service) VerifySDWANTraceChain(ctx context.Context, tenantID uint64) (*SDWANTraceVerifyResult, error) {
	if tenantID == 0 {
		return nil, errs.Invalid("缺少租户")
	}
	res := &SDWANTraceVerifyResult{
		TenantID: tenantID,
		Valid:    true,
		OK:       true,
		HeadHash: sdwanTraceGenesisHash,
	}
	expectedSeq := int64(1)
	prevHash := sdwanTraceGenesisHash
	lastSeq := int64(0)

	for {
		batch := make([]entity.SDWANTrace, 0, sdwanTraceVerifyBatch)
		err := s.Repo.DB.WithContext(ctx).Unscoped().
			Where("tenant_id = ? AND seq > ?", tenantID, lastSeq).
			Order("seq ASC").
			Limit(sdwanTraceVerifyBatch).
			Find(&batch).Error
		if err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
		if len(batch) == 0 {
			break
		}
		for i := range batch {
			row := &batch[i]
			expectedHash := sdwanTraceHash(prevHash, row)
			reason, message := "", ""
			switch {
			case row.Seq != expectedSeq:
				reason = sdwanTraceBreakSeq
				message = fmt.Sprintf("序号不连续：期望 %d，实际 %d", expectedSeq, row.Seq)
			case expectedSeq == 1 && row.PrevHash != sdwanTraceGenesisHash:
				reason = sdwanTraceBreakGenesis
				message = "创世前驱哈希不匹配"
			case row.PrevHash != prevHash:
				reason = sdwanTraceBreakPrevHash
				message = "前驱哈希不匹配"
			case expectedHash != row.Hash:
				reason = sdwanTraceBreakHash
				message = "记录哈希不匹配"
			}
			if reason != "" {
				res.Valid = false
				res.OK = false
				res.BrokenSeq = row.Seq
				res.BrokenRecordID = strconv.FormatUint(row.ID, 10)
				res.ExpectedPrevHash = prevHash
				res.ActualPrevHash = row.PrevHash
				res.ExpectedHash = expectedHash
				res.ActualHash = row.Hash
				res.Reason = reason
				res.Message = message
				res.HeadSeq = expectedSeq - 1
				res.HeadHash = prevHash
				return res, &SDWANTraceChainBrokenError{
					Result: res,
					Err: errs.ErrTraceChainBroken.WithErr(
						fmt.Errorf("序号 %d (%s): %s", row.Seq, reason, message)),
				}
			}
			prevHash = row.Hash
			expectedSeq++
			res.Total++
		}
		lastSeq = batch[len(batch)-1].Seq
	}

	res.HeadSeq = expectedSeq - 1
	res.HeadHash = prevHash
	return res, nil
}

// 断链原因机器码，供前端/告警按固定值匹配，避免依赖中文文案。
const (
	sdwanTraceBreakSeq      = "seq_mismatch"
	sdwanTraceBreakGenesis  = "genesis_mismatch"
	sdwanTraceBreakPrevHash = "prev_hash_mismatch"
	sdwanTraceBreakHash     = "hash_mismatch"
)

// SDWANTraceVerifyResult 链校验结果。
//
// Valid 与 OK 语义相同（均表示整条链通过）；OK 为历史字段保留，便于既有
// 调用方平滑迁移。断链时 Broken*/Expected*/Actual* 给出首个断点的定位信息，
// Total 为断点之前已成功校验的记录条数。
type SDWANTraceVerifyResult struct {
	TenantID         uint64 `json:"tenantId,string"`
	Total            int    `json:"total"`
	HeadSeq          int64  `json:"headSeq"`
	HeadHash         string `json:"headHash"`
	Valid            bool   `json:"valid"`
	OK               bool   `json:"ok"`
	BrokenSeq        int64  `json:"brokenSeq"`
	BrokenRecordID   string `json:"brokenRecordId"`
	ExpectedPrevHash string `json:"expectedPrevHash"`
	ActualPrevHash   string `json:"actualPrevHash"`
	ExpectedHash     string `json:"expectedHash"`
	ActualHash       string `json:"actualHash"`
	Reason           string `json:"reason"`
	Message          string `json:"message"`
}

// SDWANTraceChainBrokenError 审计链断链错误，携带首个断点的完整明细。
//
// 通过 Unwrap 暴露底层的 *errs.AppError，因此 response.Fail/FailData 仍能
// 按 ErrTraceChainBroken 的错误码与 HTTP 状态返回，行为和既有调用方一致。
type SDWANTraceChainBrokenError struct {
	Result *SDWANTraceVerifyResult
	Err    *errs.AppError
}

func (e *SDWANTraceChainBrokenError) Error() string { return e.Err.Error() }

func (e *SDWANTraceChainBrokenError) Unwrap() error { return e.Err }

// Detail 返回断链明细；未携带明细时返回 nil。
func (e *SDWANTraceChainBrokenError) Detail() *SDWANTraceVerifyResult {
	if e == nil {
		return nil
	}
	return e.Result
}

// SDWANTraceQuery 审计链查询参数。
type SDWANTraceQuery struct {
	TraceID     string `form:"traceId"`
	MsgID       string `form:"msgId"`
	ParentMsgID string `form:"parentMsgId"`
	Stage       string `form:"stage"`
	Decision    string `form:"decision"`
	NodeID      uint64 `form:"nodeId"`
	NetworkID   uint64 `form:"networkId"`
	Page        int    `form:"page"`
	PageSize    int    `form:"pageSize"`
}

// ListSDWANTraces 分页查询本租户审计记录，按序号倒序（最新在前）。
func (s *Service) ListSDWANTraces(ctx context.Context, q *SDWANTraceQuery, p *principal.Info) ([]entity.SDWANTrace, int64, error) {
	if q == nil {
		q = &SDWANTraceQuery{}
	}
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)

	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANTrace{}).Where("tenant_id = ?", tenantID)
	if v := strings.TrimSpace(q.TraceID); v != "" {
		query = query.Where("trace_id = ?", v)
	}
	if v := strings.TrimSpace(q.MsgID); v != "" {
		query = query.Where("msg_id = ?", v)
	}
	if v := strings.TrimSpace(q.ParentMsgID); v != "" {
		query = query.Where("parent_msg_id = ?", v)
	}
	if v := strings.TrimSpace(q.Stage); v != "" && v != "all" {
		query = query.Where("stage = ?", v)
	}
	if v := strings.TrimSpace(q.Decision); v != "" && v != "all" {
		query = query.Where("decision = ?", v)
	}
	if q.NodeID > 0 {
		query = query.Where("node_id = ?", q.NodeID)
	}
	if q.NetworkID > 0 {
		query = query.Where("network_id = ?", q.NetworkID)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANTrace, 0, pageSize)
	if err := query.Order("seq DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	if s.sdwanPrivacyMaskEnabled() {
		for i := range list {
			list[i].Subject = sdwanMaskIPs(list[i].Subject)
			list[i].Detail = sdwanMaskIPs(list[i].Detail)
		}
	}
	return list, total, nil
}

// AppendSDWANDataRecord 保存节点上报的数据记录，Hash 为内容哈希。
//
// 节点只能写入自己所属租户与已绑定的虚拟网络，跨节点/跨网络写入一律拒绝。
func (s *Service) AppendSDWANDataRecord(ctx context.Context, req *SDWANDataRecordAppendReq, info *principal.AgentInfo) (*entity.SDWANDataRecord, error) {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" || len(kind) > 32 {
		return nil, errs.Invalid("记录类型不能为空且不超过 32 字符")
	}
	if len(req.Payload) > sdwanDataRecordMaxPayload {
		return nil, errs.Invalid("数据载荷超过 256 KiB")
	}
	if req.NetworkID == 0 {
		return nil, errs.Invalid("缺少虚拟网络 ID")
	}
	bound, err := sdwanTableHas(ctx, s.Repo.DB, &entity.SDWANNodeNetwork{},
		"tenant_id = ? AND node_id = ? AND network_id = ?", info.TenantID, info.NodeID, req.NetworkID)
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if !bound {
		return nil, errs.ErrNodeNetworkNotFound
	}

	occurred := req.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now()
	}
	occurred = occurred.UTC().Truncate(time.Millisecond)
	now := time.Now().UTC()
	row := &entity.SDWANDataRecord{
		BaseLite: entity.BaseLite{
			ID:         id.Next(),
			CreateTime: now,
		},
		TenantID:   info.TenantID,
		NodeID:     info.NodeID,
		NetworkID:  req.NetworkID,
		Kind:       kind,
		Payload:    req.Payload,
		OccurredAt: occurred,
	}
	row.Hash = sdwanDataRecordHash(row)
	if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return row, nil
}

// AppendSDWANDataRecords 批量保存节点上报的数据记录。
//
// 语义为「全有或全无」：先完整校验全部记录（字段、条数/体积上限、网络绑定），
// 任一记录不合法即返回错误且不写入任何数据，避免节点侧出现半成功的歧义状态。
// 校验通过后在单个事务内批量插入，逐条计算与单条接口一致的内容哈希。
func (s *Service) AppendSDWANDataRecords(ctx context.Context, req *SDWANDataRecordBatchReq, info *principal.AgentInfo) (*SDWANDataRecordBatchResp, error) {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}
	if req == nil || len(req.Records) == 0 {
		return nil, errs.Invalid("批量记录不能为空")
	}
	if len(req.Records) > sdwanDataRecordBatchMaxRecords {
		return nil, errs.Invalid(fmt.Sprintf("单次最多上报 %d 条记录", sdwanDataRecordBatchMaxRecords))
	}

	now := time.Now().UTC()
	totalBytes := 0
	rows := make([]*entity.SDWANDataRecord, 0, len(req.Records))
	networkIDs := make([]uint64, 0, len(req.Records))
	seenNetwork := make(map[uint64]struct{}, len(req.Records))

	for i := range req.Records {
		item := &req.Records[i]
		kind := strings.TrimSpace(item.Kind)
		if kind == "" || len(kind) > 32 {
			return nil, errs.Invalid(fmt.Sprintf("第 %d 条记录类型不能为空且不超过 32 字符", i+1))
		}
		if len(item.Payload) > sdwanDataRecordMaxPayload {
			return nil, errs.Invalid(fmt.Sprintf("第 %d 条记录数据载荷超过 256 KiB", i+1))
		}
		totalBytes += len(item.Payload)
		if totalBytes > sdwanDataRecordBatchMaxBytes {
			return nil, errs.Invalid("批量记录载荷总量超过 1 MiB")
		}
		if item.NetworkID == 0 {
			return nil, errs.Invalid(fmt.Sprintf("第 %d 条记录缺少虚拟网络 ID", i+1))
		}
		if _, ok := seenNetwork[item.NetworkID]; !ok {
			seenNetwork[item.NetworkID] = struct{}{}
			networkIDs = append(networkIDs, item.NetworkID)
		}

		occurred := item.OccurredAt
		if occurred.IsZero() {
			occurred = now
		}
		row := &entity.SDWANDataRecord{
			BaseLite: entity.BaseLite{
				ID:         id.Next(),
				CreateTime: now,
			},
			TenantID:   info.TenantID,
			NodeID:     info.NodeID,
			NetworkID:  item.NetworkID,
			Kind:       kind,
			Payload:    item.Payload,
			OccurredAt: occurred.UTC().Truncate(time.Millisecond),
		}
		row.Hash = sdwanDataRecordHash(row)
		rows = append(rows, row)
	}

	// 一次查询校验全部涉及的虚拟网络绑定，避免逐条查库。
	var boundIDs []uint64
	if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND node_id = ? AND network_id IN ?", info.TenantID, info.NodeID, networkIDs).
		Pluck("network_id", &boundIDs).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	bound := make(map[uint64]struct{}, len(boundIDs))
	for _, networkID := range boundIDs {
		bound[networkID] = struct{}{}
	}
	for _, networkID := range networkIDs {
		if _, ok := bound[networkID]; !ok {
			return nil, errs.ErrNodeNetworkNotFound
		}
	}

	if err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.CreateInBatches(rows, 100).Error
	}); err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	resp := &SDWANDataRecordBatchResp{
		Count:   len(rows),
		Records: make([]SDWANDataRecordBatchItem, 0, len(rows)),
	}
	for _, row := range rows {
		resp.Records = append(resp.Records, SDWANDataRecordBatchItem{ID: row.ID, Hash: row.Hash})
	}
	return resp, nil
}

// SDWANDataRecordQuery 数据记录查询参数。
type SDWANDataRecordQuery struct {
	NodeID    uint64 `form:"nodeId"`
	NetworkID uint64 `form:"networkId"`
	Kind      string `form:"kind"`
	Page      int    `form:"page"`
	PageSize  int    `form:"pageSize"`
}

// ListSDWANDataRecords 分页查询本租户数据记录，按 id 倒序。
func (s *Service) ListSDWANDataRecords(ctx context.Context, q *SDWANDataRecordQuery, p *principal.Info) ([]entity.SDWANDataRecord, int64, error) {
	if q == nil {
		q = &SDWANDataRecordQuery{}
	}
	tenantID := sdwanTenantID(p)
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)

	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANDataRecord{}).Where("tenant_id = ?", tenantID)
	if q.NodeID > 0 {
		query = query.Where("node_id = ?", q.NodeID)
	}
	if q.NetworkID > 0 {
		query = query.Where("network_id = ?", q.NetworkID)
	}
	if kind := strings.TrimSpace(q.Kind); kind != "" && kind != "all" {
		query = query.Where("kind = ?", kind)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	list := make([]entity.SDWANDataRecord, 0, pageSize)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&list).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	if s.sdwanPrivacyMaskEnabled() {
		for i := range list {
			list[i].Payload = sdwanMaskIPs(list[i].Payload)
		}
	}
	return list, total, nil
}

// sdwanPrivacyMaskEnabled 采集数据/审计详情是否对读取者脱敏（指标 22）。
func (s *Service) sdwanPrivacyMaskEnabled() bool {
	return s != nil && s.Cfg != nil && s.Cfg.SDWAN.PrivacyMask
}

// sdwanMaskIPv4 把 IPv4 最后一段替换为 x（10.88.0.3 → 10.88.0.x）。
// 只处理点分十进制且每段 0-255 的地址，避免误伤版本号等普通数字串。
var sdwanIPv4Re = regexp.MustCompile(`\b((?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3})\b`)

func sdwanMaskIPs(text string) string {
	if text == "" {
		return text
	}
	return sdwanIPv4Re.ReplaceAllStringFunc(text, func(m string) string {
		parts := strings.Split(m, ".")
		if len(parts) != 4 {
			return m
		}
		parts[3] = "x"
		return strings.Join(parts, ".")
	})
}

// ---------------------------------------------------------------------------
// 内部辅助
// ---------------------------------------------------------------------------

func validateSDWANTraceEntry(entry *SDWANTraceEntry) error {
	if len(entry.TraceID) > 64 || len(entry.MsgID) > 64 || len(entry.ParentMsgID) > 64 {
		return errs.Invalid("追踪标识不能超过 64 字符")
	}
	stage := strings.TrimSpace(entry.Stage)
	if stage == "" || len(stage) > 32 {
		return errs.Invalid("审计阶段不能为空且不超过 32 字符")
	}
	if len(entry.Decision) > 16 {
		return errs.Invalid("审计结论不能超过 16 字符")
	}
	if len(entry.Subject) > 255 {
		return errs.Invalid("审计主体不能超过 255 字符")
	}
	return nil
}

// sdwanTraceCanonical 生成参与哈希的规范化字节串。
//
// 采用 "长度:值|" 长度前缀，避免字段拼接歧义。
func sdwanTraceCanonical(t *entity.SDWANTrace) string {
	var b strings.Builder
	for _, v := range []string{
		strconv.FormatUint(t.TenantID, 10),
		t.TraceID,
		t.MsgID,
		t.ParentMsgID,
		strconv.FormatUint(t.NetworkID, 10),
		strconv.FormatUint(t.NodeID, 10),
		t.Stage,
		t.Decision,
		t.Subject,
		t.Detail,
		strconv.FormatInt(t.Seq, 10),
		strconv.FormatInt(t.OccurredAt.UTC().UnixMilli(), 10),
	} {
		b.WriteString(strconv.Itoa(len(v)))
		b.WriteByte(':')
		b.WriteString(v)
		b.WriteByte('|')
	}
	return b.String()
}

// sdwanTraceHash 计算 Hash = hex(SM3(PrevHash || Canonical))。
func sdwanTraceHash(prevHash string, t *entity.SDWANTrace) string {
	sum := sm3.Sm3Sum([]byte(prevHash + sdwanTraceCanonical(t)))
	return hex.EncodeToString(sum)
}

// sdwanDataRecordHash 计算数据记录内容哈希，语义同审计链但无前驱。
func sdwanDataRecordHash(r *entity.SDWANDataRecord) string {
	var b strings.Builder
	for _, v := range []string{
		strconv.FormatUint(r.TenantID, 10),
		strconv.FormatUint(r.NodeID, 10),
		strconv.FormatUint(r.NetworkID, 10),
		r.Kind,
		r.Payload,
		strconv.FormatInt(r.OccurredAt.UTC().UnixMilli(), 10),
	} {
		b.WriteString(strconv.Itoa(len(v)))
		b.WriteByte(':')
		b.WriteString(v)
		b.WriteByte('|')
	}
	return hex.EncodeToString(sm3.Sm3Sum([]byte(b.String())))
}

func newSDWANTraceMsgID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand 在 Linux 上失败属于不可恢复的环境异常，
		// 这里回退到高精度时间避免直接 panic。
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf[:])
}
