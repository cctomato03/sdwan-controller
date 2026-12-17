package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// ---------------------------------------------------------------------------
// SDWAN 节点准入 + 证书签发编排（WS1-1c）
//
// 本文件覆盖：
//  1. 节点 CRUD（序列号全局唯一、租户隔离、删除前置校验）；
//  2. 零接触入网令牌（明文只返回一次，落库仅存 SHA-256 哈希）；
//  3. Agent 侧入网提交（幂等、令牌计数并发安全）；
//  4. 管理员审批（条件更新防重复签发、事务内完成 PKI 签发与状态推进）；
//  5. 证书续期、阻断、吊销。
//
// 事务约定：所有会同时改动节点 / 入网记录 / 证书 / IP 分配的操作都放在同一
// GORM 事务中。PKI 使用 bootstrap 注入的密钥环，IPAM 通过 Manager.WithTx(tx)
// 绑定同一事务，因此任一环节失败都会连同已写入的证书记录一起回滚；不存在“证书已签发
// 但节点状态未推进”的中间态。若未来把 PKI 换成外部 CA（HTTP 调用），必须改为
// 补偿事务（吊销刚签发的序列号），这一点在 Approve 处也留了注释。
// ---------------------------------------------------------------------------

const (
	// sdwanDefaultEnrollmentTTL 入网令牌默认有效期（与 config 默认值保持一致）。
	sdwanDefaultEnrollmentTTL = 24 * time.Hour
	// sdwanMaxEnrollmentTTL 入网令牌最长有效期，避免长期有效的“万能钥匙”。
	sdwanMaxEnrollmentTTL = 30 * 24 * time.Hour
	// sdwanMaxEnrollmentUses 单令牌最大使用次数，防止令牌被批量复用。
	sdwanMaxEnrollmentUses = 1000
	// sdwanEnrollTokenBytes 令牌随机字节数：256 bit，足以抵抗离线枚举。
	sdwanEnrollTokenBytes = 32
)

// sdwanNodeStatuses 节点状态合法集合，与 entity.SDWANNode.Status 注释保持一致。
var sdwanNodeStatuses = map[string]struct{}{
	"pending": {}, "online": {}, "offline": {}, "blocked": {}, "revoked": {},
}

// sdwanNodeRoles 节点在虚拟网络中的角色合法集合。
var sdwanNodeRoles = map[string]struct{}{
	"member": {}, "relay": {}, "lighthouse": {},
}

// ---------------------------------------------------------------------------
// 请求 / 响应模型
// ---------------------------------------------------------------------------

// SDWANNodeReq 节点创建/更新参数。
type SDWANNodeReq struct {
	Name       string `json:"name" binding:"max=128"`
	SN         string `json:"sn" binding:"required,max=128"`
	DeviceID   string `json:"deviceId" binding:"max=64"`
	Hostname   string `json:"hostname" binding:"max=128"`
	Arch       string `json:"arch" binding:"max=32"`
	OS         string `json:"os" binding:"max=64"`
	DeviceType string `json:"deviceType" binding:"max=32"`
	RegionID   uint64 `json:"regionId,string"`
	Site       string `json:"site" binding:"max=128"`
	Location   string `json:"location" binding:"max=255"`
	PublicIP   string `json:"publicIp" binding:"max=64"`
	MgmtIP     string `json:"mgmtIp" binding:"max=64"`
	Tags       string `json:"tags"`
	Attributes string `json:"attributes"`
	RemarkInfo string `json:"remarkInfo"`
	Status     string `json:"status" binding:"max=16"`
}

// SDWANEnrollmentTokenReq 入网令牌创建参数。
type SDWANEnrollmentTokenReq struct {
	Name           string   `json:"name" binding:"max=128"`
	NodeHint       string   `json:"nodeHint" binding:"max=128"`
	NetworkIDs     []uint64 `json:"networkIds"`
	Role           string   `json:"role" binding:"max=32"`
	MaxUses        int      `json:"maxUses"`
	ExpiresInHours int      `json:"expiresInHours"`
}

// SDWANEnrollmentTokenIssued 令牌签发结果。
//
// PlainToken 是唯一一次明文返回；数据库只有 TokenHash / TokenHint。
type SDWANEnrollmentTokenIssued struct {
	Token      *entity.SDWANEnrollmentToken `json:"token"`
	PlainToken string                       `json:"plainToken"`
}

// SDWANEnrollmentSubmitReq Agent 入网提交参数（无租户主体，凭令牌识别租户）。
// SDWANEnrollmentResult 入网提交结果。
type SDWANEnrollmentResult struct {
	Node       *entity.SDWANNode       `json:"node"`
	Enrollment *entity.SDWANEnrollment `json:"enrollment"`
}

// SDWANApproveNodeReq 管理员审批参数。
type SDWANApproveNodeReq struct {
	// NetworkIDs 为空时，审批节点当前处于 joining 的全部绑定。
	NetworkIDs   []uint64 `json:"networkIds"`
	Role         string   `json:"role" binding:"max=32"`
	LifetimeDays int      `json:"lifetimeDays"`
	Remark       string   `json:"remark" binding:"max=255"`
}

// SDWANNodeCredential 一次性下发的节点证书材料。
//
// KeyPEM 只在当前响应中出现，不能写入 sdwan_node（节点表无任何私钥字段）。
// SDWANApproveNodeResult 审批结果：数据面证书按网络各一份，管理通道证书一份。
type SDWANApproveNodeResult struct {
	Node        *entity.SDWANNode       `json:"node"`
	Enrollment  *entity.SDWANEnrollment `json:"enrollment"`
	Credentials []SDWANNodeCredential   `json:"credentials"`
	Mgmt        *SDWANNodeCredential    `json:"mgmt"`
}

// ---------------------------------------------------------------------------
// 节点 CRUD
// ---------------------------------------------------------------------------

// CreateSDWANNode 创建节点。
//
// SN 为全局唯一（含软删除记录，与数据库唯一索引语义一致），跨租户重复时统一
// 返回“序列号已存在”，避免泄漏其它租户的设备信息。
func (s *Service) CreateSDWANNode(ctx context.Context, req *SDWANNodeReq, p *principal.Info) (*entity.SDWANNode, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	sn := strings.TrimSpace(req.SN)
	if sn == "" {
		return nil, errs.Invalid("序列号不能为空")
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	if len(deviceID) > 64 {
		return nil, errs.Invalid("设备唯一标识不能超过 64 字符")
	}
	if err := validateSDWANNodePayload(req); err != nil {
		return nil, err
	}
	status := "pending"
	if raw := strings.TrimSpace(req.Status); raw != "" {
		st, ok := sdwanNodeStatus(raw)
		if !ok {
			return nil, errs.Invalid("节点状态不合法")
		}
		status = st
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		// Agent 入网时通常没有业务名称，默认取 SN，便于后台检索。
		name = sn
	}

	now := time.Now()
	node := &entity.SDWANNode{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
		},
		TenantID:   tenantID,
		Name:       name,
		SN:         sn,
		DeviceID:   deviceID,
		Hostname:   strings.TrimSpace(req.Hostname),
		Arch:       strings.TrimSpace(req.Arch),
		OS:         strings.TrimSpace(req.OS),
		DeviceType: strings.TrimSpace(req.DeviceType),
		RegionID:   req.RegionID,
		Site:       strings.TrimSpace(req.Site),
		Location:   strings.TrimSpace(req.Location),
		PublicIP:   strings.TrimSpace(req.PublicIP),
		MgmtIP:     strings.TrimSpace(req.MgmtIP),
		Tags:       strings.TrimSpace(req.Tags),
		Attributes: strings.TrimSpace(req.Attributes),
		Status:     status,
		RemarkInfo: strings.TrimSpace(req.RemarkInfo),
	}

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		dup, err := sdwanNodeSNExists(ctx, tx, sn, 0)
		if err != nil {
			return err
		}
		if dup {
			return errs.Invalid("序列号已存在")
		}
		if err := tx.Create(node).Error; err != nil {
			// 唯一索引是最终防线：并发创建同 SN 时数据库会拒绝，这里转成业务错误。
			if isSDWANDuplicateErr(err) {
				return errs.Invalid("序列号已存在")
			}
			return errs.ErrDB.WithErr(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return node, nil
}

// UpdateSDWANNode 更新节点（仅本租户节点）。
func (s *Service) UpdateSDWANNode(ctx context.Context, nodeID uint64, req *SDWANNodeReq, p *principal.Info) (*entity.SDWANNode, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}

		sn := strings.TrimSpace(req.SN)
		if sn == "" {
			return errs.Invalid("序列号不能为空")
		}
		if err := validateSDWANNodePayload(req); err != nil {
			return err
		}
		if sn != node.SN {
			dup, err := sdwanNodeSNExists(ctx, tx, sn, nodeID)
			if err != nil {
				return err
			}
			if dup {
				return errs.Invalid("序列号已存在")
			}
		}

		status := node.Status
		if raw := strings.TrimSpace(req.Status); raw != "" {
			st, ok := sdwanNodeStatus(raw)
			if !ok {
				return errs.Invalid("节点状态不合法")
			}
			status = st
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = node.Name
		}

		now := time.Now()
		updates := map[string]any{
			"name":        name,
			"sn":          sn,
			"hostname":    strings.TrimSpace(req.Hostname),
			"arch":        strings.TrimSpace(req.Arch),
			"os":          strings.TrimSpace(req.OS),
			"device_type": strings.TrimSpace(req.DeviceType),
			"region_id":   req.RegionID,
			"site":        strings.TrimSpace(req.Site),
			"location":    strings.TrimSpace(req.Location),
			"public_ip":   strings.TrimSpace(req.PublicIP),
			"mgmt_ip":     strings.TrimSpace(req.MgmtIP),
			"tags":        strings.TrimSpace(req.Tags),
			"attributes":  strings.TrimSpace(req.Attributes),
			"remark_info": strings.TrimSpace(req.RemarkInfo),
			"status":      status,
			"update_by":   userID,
			"update_time": now,
		}
		res := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", nodeID, tenantID).
			Updates(updates)
		if res.Error != nil {
			if isSDWANDuplicateErr(res.Error) {
				return errs.Invalid("序列号已存在")
			}
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrNodeNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.loadSDWANNode(ctx, tenantID, nodeID)
}

// DeleteSDWANNode 删除节点（软删除）。
//
// 删除前强制校验：节点不能仍在虚拟网络中（active/joining），也不能持有未释放的
// IP 分配。满足条件后在同一事务内吊销全部证书、释放地址，避免留下孤儿凭证。
func (s *Service) DeleteSDWANNode(ctx context.Context, nodeID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}

		hasActive, err := sdwanTableHas(ctx, tx, &entity.SDWANNodeNetwork{},
			"tenant_id = ? AND node_id = ? AND status IN ?", tenantID, nodeID, []string{"active", "joining"})
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if hasActive {
			return errs.Invalid("节点仍在线或正在入网，请先退出虚拟网络")
		}

		var allocs int64
		if err := tx.Model(&entity.SDWANIPAllocation{}).
			Where("tenant_id = ? AND node_id = ? AND status IN ?", tenantID, nodeID, []string{"allocated", "reserved"}).
			Count(&allocs).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if allocs > 0 {
			return errs.Invalid("节点仍存在未释放的 IP 分配")
		}

		if err := s.tearDownSDWANNode(ctx, tx, tenantID, nodeID, userID, "节点已删除", "left"); err != nil {
			return err
		}

		res := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", nodeID, tenantID).
			Updates(map[string]any{
				"status":      "revoked",
				"remark_info": strings.TrimSpace(node.RemarkInfo),
				"deleted":     now.UnixMilli(),
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrNodeNotFound
		}
		return nil
	})
}

// GetSDWANNode 获取节点详情（严格租户隔离）。
func (s *Service) GetSDWANNode(ctx context.Context, nodeID uint64, p *principal.Info) (*entity.SDWANNode, error) {
	return s.loadSDWANNode(ctx, sdwanTenantID(p), nodeID)
}

// ListSDWANNodes 分页查询节点，按 id 倒序；status 为空或 all 表示不过滤。
func (s *Service) ListSDWANNodes(ctx context.Context, keyword, status string, page, pageSize int, p *principal.Info) ([]entity.SDWANNode, int64, error) {
	tenantID := sdwanTenantID(p)
	page, pageSize = normalizeSDWANPage(page, pageSize)

	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNode{}).Where("tenant_id = ?", tenantID)
	if kw := strings.TrimSpace(keyword); kw != "" {
		like := "%" + kw + "%"
		query = query.Where("(name LIKE ? OR sn LIKE ? OR hostname LIKE ?)", like, like, like)
	}
	if st := strings.ToLower(strings.TrimSpace(status)); st != "" && st != "all" {
		if _, ok := sdwanNodeStatuses[st]; !ok {
			return nil, 0, errs.Invalid("节点状态不合法")
		}
		query = query.Where("status = ?", st)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	var nodes []entity.SDWANNode
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&nodes).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return nodes, total, nil
}

// ---------------------------------------------------------------------------
// 入网令牌
// ---------------------------------------------------------------------------

// CreateSDWANEnrollmentToken 创建入网令牌。
//
// 安全约定：
//   - 令牌由 crypto/rand 生成 32 字节，只在本响应返回一次；
//   - 数据库仅保存 SHA-256 哈希（token_hash）与末 6 位提示（token_hint），
//     即使库被读取也无法还原明文；
//   - 绑定网络必须属于当前租户，防止令牌把节点引到其它租户的网络。
func (s *Service) CreateSDWANEnrollmentToken(ctx context.Context, req *SDWANEnrollmentTokenReq, p *principal.Info) (*SDWANEnrollmentTokenIssued, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	maxUses := req.MaxUses
	if maxUses <= 0 {
		maxUses = 1
	}
	if maxUses > sdwanMaxEnrollmentUses {
		return nil, errs.Invalid(fmt.Sprintf("令牌最大使用次数不能超过 %d", sdwanMaxEnrollmentUses))
	}
	if req.ExpiresInHours < 0 {
		return nil, errs.Invalid("令牌有效期不能为负数")
	}

	ttl := sdwanDefaultEnrollmentTTL
	if s.Cfg != nil && s.Cfg.SDWAN.EnrollmentTTL > 0 {
		ttl = s.Cfg.SDWAN.EnrollmentTTL
	}
	if req.ExpiresInHours > 0 {
		ttl = time.Duration(req.ExpiresInHours) * time.Hour
	}
	if ttl > sdwanMaxEnrollmentTTL {
		return nil, errs.Invalid("令牌有效期不能超过 30 天")
	}

	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = "member"
	}
	if _, ok := sdwanNodeRoles[role]; !ok {
		return nil, errs.Invalid("节点角色不合法")
	}

	networkIDs, err := uniqueSDWANIDs(req.NetworkIDs)
	if err != nil {
		return nil, err
	}

	plain, err := randomSDWANToken()
	if err != nil {
		return nil, errs.ErrInternal.WithErr(err)
	}
	hash := sdwanTokenHash(plain)
	hint := plain
	if len(hint) > 6 {
		hint = hint[len(hint)-6:]
	}

	now := time.Now()
	expiresAt := now.Add(ttl)
	token := &entity.SDWANEnrollmentToken{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   userID,
			CreateTime: now,
			UpdateBy:   userID,
			UpdateTime: &now,
			Remark:     strings.TrimSpace(req.Name),
		},
		TenantID:   tenantID,
		Name:       strings.TrimSpace(req.Name),
		TokenHash:  hash,
		TokenHint:  hint,
		NodeHint:   strings.TrimSpace(req.NodeHint),
		NetworkIDs: encodeSDWANIDs(networkIDs),
		Role:       role,
		MaxUses:    maxUses,
		UsedCount:  0,
		ExpiresAt:  &expiresAt,
		Status:     "active",
	}

	if err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(networkIDs) > 0 {
			var count int64
			if err := tx.Model(&entity.SDWANNetwork{}).
				Where("tenant_id = ? AND id IN ?", tenantID, networkIDs).
				Count(&count).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
			if int(count) != len(networkIDs) {
				return errs.ErrNetworkNotFound
			}
		}
		if err := tx.Create(token).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	return &SDWANEnrollmentTokenIssued{Token: token, PlainToken: plain}, nil
}

// ListSDWANEnrollmentTokens 分页查询本租户令牌，按 id 倒序。
func (s *Service) ListSDWANEnrollmentTokens(ctx context.Context, page, pageSize int, p *principal.Info) ([]entity.SDWANEnrollmentToken, int64, error) {
	tenantID := sdwanTenantID(p)
	page, pageSize = normalizeSDWANPage(page, pageSize)

	query := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANEnrollmentToken{}).Where("tenant_id = ?", tenantID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	var tokens []entity.SDWANEnrollmentToken
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&tokens).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	return tokens, total, nil
}

// RevokeSDWANEnrollmentToken 吊销令牌。
//
// 已吊销视为幂等成功；已耗尽/已过期不可吊销（没有可回收的使用额度），
// 返回入网阶段错误。
func (s *Service) RevokeSDWANEnrollmentToken(ctx context.Context, tokenID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var token entity.SDWANEnrollmentToken
		err := tx.Where("id = ? AND tenant_id = ?", tokenID, tenantID).Take(&token).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errs.ErrEnrollTokenInvalid
		}
		if err != nil {
			return errs.ErrDB.WithErr(err)
		}

		switch token.Status {
		case "revoked":
			return nil
		case "exhausted", "expired":
			return errs.ErrEnrollStageInvalid
		case "active":
			// 继续下面校验
		default:
			return errs.ErrEnrollStageInvalid
		}
		if token.ExpiresAt != nil && !token.ExpiresAt.After(now) {
			return errs.ErrEnrollStageInvalid
		}

		// 条件更新避免与 Submit 的并发计数互相覆盖；只有仍为 active 时才吊销。
		res := tx.Model(&entity.SDWANEnrollmentToken{}).
			Where("id = ? AND tenant_id = ? AND status = ?", tokenID, tenantID, "active").
			Updates(map[string]any{
				"status":      "revoked",
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			// 并发下已被使用至耗尽或被其它请求吊销。
			return errs.ErrEnrollStageInvalid
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// Agent 入网提交
// ---------------------------------------------------------------------------

// SubmitSDWANEnrollment Agent 提交入网申请（无租户主体，仅凭令牌）。
//
// 幂等性：同一令牌 + 同一 SN 重复提交会直接返回已有的节点与入网记录，不重复
// 消耗 MaxUses。这一点必须早于“令牌耗尽”判断，否则默认 MaxUses=1 的令牌在
// Agent 重试时会误报“使用次数已耗尽”。
func (s *Service) SubmitSDWANEnrollment(ctx context.Context, req *SDWANEnrollmentSubmitReq, clientIP string) (*SDWANEnrollmentResult, error) {
	if req == nil {
		return nil, errs.Invalid("请求参数不能为空")
	}
	plain := strings.TrimSpace(req.Token)
	if plain == "" {
		return nil, errs.ErrEnrollTokenInvalid
	}
	sn := strings.TrimSpace(req.SN)
	if sn == "" {
		return nil, errs.Invalid("序列号不能为空")
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	if len(deviceID) > 64 {
		return nil, errs.Invalid("设备唯一标识不能超过 64 字符")
	}
	if err := validateSDWANEnrollmentPayload(req); err != nil {
		return nil, err
	}

	tenantID, token, err := s.loadSDWANEnrollmentToken(ctx, plain)
	if err != nil {
		return nil, err
	}
	now := time.Now()

	// 令牌本身失效（吊销/过期）不能用于任何新动作；但已入网的重复提交在下面
	// 会先命中幂等分支，因此这里不因 UsedCount 耗尽而直接拒绝。
	if token.Status == "revoked" || token.Status == "expired" {
		return nil, errs.ErrEnrollTokenUsed
	}
	if token.ExpiresAt != nil && !token.ExpiresAt.After(now) {
		return nil, errs.ErrEnrollTokenUsed
	}
	// 签名与防重放：开关开启时必须校验通过，且 nonce 未被占用。
	if err := s.verifySDWANEnrollSignature(ctx, plain, http.MethodPost, sdwanEnrollPathSubmit,
		req.Timestamp, req.Nonce, req.Signature, sn); err != nil {
		return nil, err
	}

	var result *SDWANEnrollmentResult
	err = s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var node entity.SDWANNode
		// 包含软删除记录：节点被吊销/删除后仍占用 SN 唯一索引，重新入网必须
		// 复用并恢复该记录，否则会报「序列号已存在」而无法重新注册。
		nodeErr := tx.Unscoped().Where("tenant_id = ? AND sn = ?", tenantID, sn).Take(&node).Error
		switch {
		case nodeErr == nil:
			if node.Deleted != 0 {
				// 恢复软删除记录：清空删除时间并回到待审批（保留原 ID 与设备标识）。
				if err := tx.Unscoped().Model(&entity.SDWANNode{}).
					Where("id = ? AND tenant_id = ?", node.ID, tenantID).
					Updates(map[string]any{
						"deleted":     0,
						"status":      "pending",
						"cert_serial": "",
						"update_time": now,
					}).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
				node.Deleted = 0
				node.Status = "pending"
				node.CertSerial = ""
				// 吊销时可能仍有 ready 入网记录与残留绑定，一并清理后再走审批。
				if err := s.resetSDWANNodeForReenroll(ctx, tx, tenantID, node.ID, now); err != nil {
					return err
				}
			}
			// 复用已有设备；阻断设备不允许重新入网。
			if node.Status == "blocked" {
				return errs.ErrNodeBlocked
			}
			// 幂等分支：同令牌 + 同 SN 已有入网记录则直接返回。
			var existing entity.SDWANEnrollment
			qerr := tx.Where("tenant_id = ? AND token_id = ? AND node_id = ? AND sn = ?", tenantID, token.ID, node.ID, sn).
				Order("id DESC").Take(&existing).Error
			if qerr == nil {
				if err := s.BindSDWANInventoryOnEnroll(ctx, tx, tenantID, deviceID, sn, node.ID); err != nil {
					return err
				}
				result = &SDWANEnrollmentResult{Node: &node, Enrollment: &existing}
				return nil
			}
			if !errors.Is(qerr, gorm.ErrRecordNotFound) {
				return errs.ErrDB.WithErr(qerr)
			}
			// 设备唯一标识不可变：已有值必须与上报一致，空值补录。
			if deviceID != "" {
				if node.DeviceID != "" && node.DeviceID != deviceID {
					return errs.ErrIdentityMismatch
				}
				node.DeviceID = deviceID
			}
			// 非幂等场景：刷新 Agent 上报的可变字段。
			updates := sdwanEnrollmentNodeUpdates(req, now)
			if deviceID != "" {
				updates["device_id"] = deviceID
			}
			// 重新入网（设备回滚到未注册后再次注册）：
			// 已在线/离线的节点必须回到「待审批」，否则审批只接受 pending，
			// 会出现「节点显示在线但拿不到新凭据」的死锁。同时吊销旧 Agent 令牌
			// 与旧绑定关系，避免旧凭据继续可用。
			switch node.Status {
			case "online", "offline":
				updates["status"] = "pending"
				updates["cert_serial"] = ""
				if err := s.resetSDWANNodeForReenroll(ctx, tx, tenantID, node.ID, now); err != nil {
					return err
				}
			}
			if len(updates) > 0 {
				if err := tx.Model(&entity.SDWANNode{}).
					Where("id = ? AND tenant_id = ?", node.ID, tenantID).
					Updates(updates).Error; err != nil {
					return errs.ErrDB.WithErr(err)
				}
			}
		case errors.Is(nodeErr, gorm.ErrRecordNotFound):
			// 新设备：先落 pending 节点，审批通过后才变为 online。
			node = entity.SDWANNode{
				Base: entity.Base{
					ID:         id.Next(),
					CreateTime: now,
					UpdateTime: &now,
				},
				TenantID:   tenantID,
				Name:       sn,
				SN:         sn,
				DeviceID:   deviceID,
				Hostname:   strings.TrimSpace(req.Hostname),
				Arch:       strings.TrimSpace(req.Arch),
				OS:         strings.TrimSpace(req.OS),
				DeviceType: strings.TrimSpace(req.DeviceType),
				PublicIP:   strings.TrimSpace(req.PublicIP),
				Status:     "pending",
			}
			if err := tx.Create(&node).Error; err != nil {
				// 交给外层根据唯一索引冲突做去重查询（并发同 SN 提交）。
				return err
			}
		default:
			return errs.ErrDB.WithErr(nodeErr)
		}

		// 库存对账：设备必须在台账登记且已出库（sdwan.inventory_required=true 时强制）。
		if err := s.BindSDWANInventoryOnEnroll(ctx, tx, tenantID, deviceID, sn, node.ID); err != nil {
			return err
		}

		newUsed := token.UsedCount + 1
		newStatus := "active"
		if newUsed >= token.MaxUses {
			newStatus = "exhausted"
		}
		// 乐观条件更新：仅当计数仍等于读取值且令牌仍 active 时生效。
		// 不能写成 used_count = used_count + 1 后再判断，MySQL 的 SET 从左到右
		// 求值会让 status 判断读到已自增的值，产生边界错误。
		res := tx.Model(&entity.SDWANEnrollmentToken{}).
			Where("id = ? AND used_count = ? AND status = ? AND (expires_at IS NULL OR expires_at > ?)",
				token.ID, token.UsedCount, "active", now).
			Updates(map[string]any{
				"used_count":  newUsed,
				"status":      newStatus,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrEnrollTokenUsed
		}

		enrollment := &entity.SDWANEnrollment{
			Base: entity.Base{
				ID:         id.Next(),
				CreateTime: now,
				UpdateTime: &now,
			},
			TenantID:  tenantID,
			NodeID:    node.ID,
			TokenID:   token.ID,
			SN:        sn,
			DeviceID:  deviceID,
			Stage:     "requested",
			ClientIP:  strings.TrimSpace(clientIP),
			AgentArch: strings.TrimSpace(req.Arch),
		}
		if err := tx.Create(enrollment).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		result = &SDWANEnrollmentResult{Node: &node, Enrollment: enrollment}
		return nil
	})
	if err == nil {
		return result, nil
	}

	// 并发创建同 SN 时唯一索引报错。事务回滚后重新查询，若另一请求已完成
	// 入网，则按幂等语义返回其结果；否则说明 SN 已被其它租户占用。
	if isSDWANDuplicateErr(err) {
		if replay, rerr := s.loadSDWANEnrollmentReplay(ctx, tenantID, token.ID, sn); rerr == nil && replay != nil {
			return replay, nil
		}
		return nil, errs.Invalid("序列号已存在")
	}
	return nil, err
}

// ---------------------------------------------------------------------------
// 审批与证书签发
// ---------------------------------------------------------------------------

// ApproveSDWANNode 管理员审批节点入网并签发证书。
//
// 防重复签发：先用条件 UPDATE 把节点从 pending 认领为 online（WHERE status =
// 'pending'）。并发的第二次审批 RowsAffected=0，直接返回阶段错误，因此不会
// 生成第二套证书。整个审批（节点状态、证书、身份、绑定、入网记录）共享同一
// 事务；PKI 使用事务内的 pki.Service，任何一步失败都会回滚已写入的证书。
//
// 生产注意：当前 PKI 是本地库内签发，所以事务回滚即等于“未签发”。若未来接入
// 外部 CA，必须在事务失败分支显式吊销已签发的序列号（补偿事务）。
func (s *Service) ApproveSDWANNode(ctx context.Context, nodeID uint64, req *SDWANApproveNodeReq, p *principal.Info) (*SDWANApproveNodeResult, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	if req == nil {
		req = &SDWANApproveNodeReq{}
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = "member"
	}
	if _, ok := sdwanNodeRoles[role]; !ok {
		return nil, errs.Invalid("节点角色不合法")
	}
	if req.LifetimeDays < 0 {
		return nil, errs.Invalid("证书有效期不能为负数")
	}
	lifetime := pki.DefaultLeafLifetime
	if req.LifetimeDays > 0 {
		lifetime = time.Duration(req.LifetimeDays) * 24 * time.Hour
	}

	keyring := s.PKIKeyring
	if keyring == nil {
		return nil, sdwanRuntimeErr("PKI 密钥环")
	}

	now := time.Now()
	var result *SDWANApproveNodeResult

	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}

		// 条件更新即“认领”：只有 pending 节点能进入审批，天然防止并发重复签发。
		claim := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ? AND status = ?", nodeID, tenantID, "pending").
			Updates(map[string]any{
				"status":      "online",
				"update_by":   userID,
				"update_time": now,
			})
		if claim.Error != nil {
			return errs.ErrDB.WithErr(claim.Error)
		}
		if claim.RowsAffected == 0 {
			var count int64
			if err := tx.Model(&entity.SDWANNode{}).
				Where("id = ? AND tenant_id = ?", nodeID, tenantID).
				Count(&count).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
			if count == 0 {
				return errs.ErrNodeNotFound
			}
			return errs.ErrEnrollStageInvalid
		}

		bindings, err := s.resolveSDWANApprovalBindings(ctx, tx, tenantID, nodeID, req, role, userID, now)
		if err != nil {
			return err
		}

		pkiSvc := pki.New(tx, keyring)
		credentials := make([]SDWANNodeCredential, 0, len(bindings))
		var nodeSerial string
		var remarks []string

		for _, binding := range bindings {
			net, err := loadSDWANNetworkTx(ctx, tx, tenantID, binding.NetworkID)
			if err != nil {
				return err
			}
			if net.Status != 1 {
				return errs.ErrNetworkDisabled
			}

			vip, vipErr := s.allocateSDWANNodeVIP(ctx, tx, tenantID, nodeID, net, &binding)
			if vipErr != nil || vip == "" {
				// 数据面地址缺失不应阻断管理面入网：证书签发要求至少一个地址段，
				// 这里保留绑定并记录原因，管理证书照常签发；补齐子网/地址后可通过
				// 重新审批或证书续期补发数据面证书。
				reason := "没有可分配的虚拟地址"
				if vipErr != nil {
					reason = vipErr.Error()
				}
				remarks = append(remarks, fmt.Sprintf("网络 %s 未分配虚拟 IP（%s），暂未签发数据面证书", net.Code, reason))
				continue
			}
			subnetCIDRs, err := s.sdwanNodeCertSubnetCIDRs(ctx, tx, tenantID, net.ID, nodeID)
			if err != nil {
				return err
			}
			certNetworks, err := sdwanCertNetworks(vip, net.CIDR, subnetCIDRs)
			if err != nil {
				return err
			}

			ca, err := pkiSvc.EnsureCA(ctx, pki.CARequest{
				TenantID:  tenantID,
				NetworkID: net.ID,
				Kind:      pki.CAKindECDSA,
				Name:      net.Code + "-ca",
				Subject:   "CN=" + net.Code + ",O=Showye",
				Lifetime:  pki.DefaultCALifetime,
			})
			if err != nil {
				return err
			}

			issued, err := pkiSvc.Issue(ctx, pki.IssueRequest{
				TenantID:     tenantID,
				NetworkID:    net.ID,
				CAID:         ca.ID,
				NodeID:       nodeID,
				Kind:         pki.KindNebula,
				CommonName:   node.SN,
				Organization: "Showye",
				Networks:     certNetworks,
				Groups:       []string{role},
				Lifetime:     lifetime,
				Remark:       strings.TrimSpace(req.Remark),
				CreateBy:     userID,
			})
			if err != nil {
				return err
			}
			nodeSerial = issued.Cert.Serial
			credentials = append(credentials, SDWANNodeCredential{
				NetworkID:   net.ID,
				NodeID:      nodeID,
				Kind:        pki.KindNebula,
				Serial:      issued.Cert.Serial,
				Fingerprint: issued.Fingerprint,
				CertPEM:     issued.CertPEM,
				KeyPEM:      issued.KeyPEM,
				CAPEM:       issued.CAPEM,
				VirtualIP:   vip,
				NotAfter:    issued.Cert.NotAfter,
			})
		}

		// 管理通道证书：租户级 mTLS 身份（NetworkID=0），与数据面网络解耦。
		mgmtCA, err := pkiSvc.EnsureCA(ctx, pki.CARequest{
			TenantID: tenantID,
			Kind:     pki.CAKindECDSA,
			Name:     "sdwan-mgmt-ecdsa-ca",
			Subject:  "CN=Showye SDWAN Mgmt,O=Showye",
			Lifetime: pki.DefaultCALifetime,
		})
		if err != nil {
			return err
		}
		mgmtReq := pki.IssueRequest{
			TenantID:     tenantID,
			CAID:         mgmtCA.ID,
			NodeID:       nodeID,
			Kind:         pki.KindMgmt,
			CommonName:   node.SN,
			Organization: "Showye",
			Lifetime:     lifetime,
			Remark:       strings.TrimSpace(req.Remark),
			CreateBy:     userID,
		}
		if ip := strings.TrimSpace(node.MgmtIP); ip != "" {
			if _, err := netip.ParseAddr(ip); err == nil {
				mgmtReq.IPs = []string{ip}
			}
		}
		if host := strings.TrimSpace(node.Hostname); host != "" {
			mgmtReq.DNSNames = []string{host}
		}
		mgmtIssued, err := pkiSvc.Issue(ctx, mgmtReq)
		if err != nil {
			return err
		}
		mgmt := &SDWANNodeCredential{
			NetworkID:   0,
			NodeID:      nodeID,
			Kind:        pki.KindMgmt,
			Serial:      mgmtIssued.Cert.Serial,
			Fingerprint: mgmtIssued.Fingerprint,
			CertPEM:     mgmtIssued.CertPEM,
			KeyPEM:      mgmtIssued.KeyPEM,
			CAPEM:       mgmtIssued.CAPEM,
			NotAfter:    mgmtIssued.Cert.NotAfter,
		}

		// 激活绑定（含新建的 joining 记录），配置版本 +1 触发 Agent 拉取。
		if len(bindings) > 0 {
			networkIDs := make([]uint64, 0, len(bindings))
			for _, b := range bindings {
				networkIDs = append(networkIDs, b.NetworkID)
			}
			if err := tx.Model(&entity.SDWANNodeNetwork{}).
				Where("tenant_id = ? AND node_id = ? AND network_id IN ?", tenantID, nodeID, networkIDs).
				Updates(map[string]any{
					"status":         "active",
					"config_version": gorm.Expr("config_version + 1"),
					"joined_at":      now,
					"update_by":      userID,
					"update_time":    now,
				}).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
		}

		// 入网记录推进到 ready；已完成或失败的记录保持不变。
		if err := tx.Model(&entity.SDWANEnrollment{}).
			Where("tenant_id = ? AND node_id = ? AND stage IN ?", tenantID, nodeID, []string{"requested", "verified", "certified", "waiting"}).
			Updates(map[string]any{
				"stage":        "ready",
				"completed_at": now,
				"update_by":    userID,
				"update_time":  now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}

		nodeUpdates := map[string]any{
			"status":      "online",
			"enrolled_at": now,
			"update_by":   userID,
			"update_time": now,
		}
		if nodeSerial != "" {
			nodeUpdates["cert_serial"] = nodeSerial
		}
		if len(remarks) > 0 {
			nodeUpdates["remark_info"] = strings.Join(remarks, "；")
		}
		if err := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", nodeID, tenantID).
			Updates(nodeUpdates).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}

		fresh, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}
		var enrollment entity.SDWANEnrollment
		enrErr := tx.Where("tenant_id = ? AND node_id = ?", tenantID, nodeID).
			Order("id DESC").Take(&enrollment).Error
		if enrErr != nil && !errors.Is(enrErr, gorm.ErrRecordNotFound) {
			return errs.ErrDB.WithErr(enrErr)
		}

		result = &SDWANApproveNodeResult{
			Node:        fresh,
			Credentials: credentials,
			Mgmt:        mgmt,
		}
		if enrErr == nil {
			result.Enrollment = &enrollment
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// 续期 / 阻断 / 吊销
// ---------------------------------------------------------------------------

// RenewSDWANNodeCert 续期节点在指定网络上最近一张数据面证书。
//
// 旧证书由 pki.Renew 标记为 renewed，新序列号写回 node.cert_serial；
// 绑定配置版本 +1，使 Agent 重新拉取证书与网络配置。
func (s *Service) RenewSDWANNodeCert(ctx context.Context, nodeID, networkID uint64, lifetime time.Duration, p *principal.Info) (*SDWANNodeCredential, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	keyring := s.PKIKeyring
	if keyring == nil {
		return nil, sdwanRuntimeErr("PKI 密钥环")
	}

	var credential *SDWANNodeCredential
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}
		if node.Status == "blocked" {
			return errs.ErrNodeBlocked
		}
		if node.Status == "revoked" {
			return errs.ErrEnrollStageInvalid
		}

		// 找到该节点在该网络最近一次签发的数据面证书。只续期 issued 状态，
		// 已吊销/已续期的证书不允许再次续期。
		var cert entity.SDWANCert
		qerr := tx.Where("tenant_id = ? AND node_id = ? AND network_id = ? AND kind = ? AND status = ?",
			tenantID, nodeID, networkID, pki.KindNebula, "issued").
			Order("id DESC").Take(&cert).Error
		if errors.Is(qerr, gorm.ErrRecordNotFound) {
			return errs.ErrCertNotFound
		}
		if qerr != nil {
			return errs.ErrDB.WithErr(qerr)
		}

		// 续期必须按当前网络/子网重新推导网段：pki.Renew 会原样复制旧证书的
		// networks，旧版本签出的 /32 证书若走续期将永远无法自愈，因此先做网段协商。
		pkiSvc := pki.New(tx, keyring)
		var issued *pki.IssuedCert
		expected, expErr := s.sdwanNodeExpectedCertNetworks(ctx, tx, tenantID, networkID, nodeID)
		if expErr != nil {
			return expErr
		}
		if len(expected) > 0 && sdwanNodeCertNeedsReissue(cert.CertPEM, expected) {
			groups := splitSDWANCertGroups(cert.Groups)
			if len(groups) == 0 {
				groups = []string{"node"}
			}
			issued, err = pkiSvc.Reissue(ctx, tx, tenantID, cert.Serial, pki.IssueRequest{
				TenantID:     tenantID,
				NetworkID:    networkID,
				CAID:         cert.CAID,
				NodeID:       nodeID,
				Kind:         pki.KindNebula,
				CommonName:   node.SN,
				Organization: cert.Org,
				Networks:     expected,
				Groups:       groups,
				Lifetime:     lifetime,
				RenewedFrom:  cert.Serial,
				Remark:       "证书续期（网段协商）",
				CreateBy:     userID,
			})
		} else {
			issued, err = pkiSvc.Renew(ctx, tenantID, cert.Serial, lifetime)
		}
		if err != nil {
			return err
		}

		now := time.Now()
		if err := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", nodeID, tenantID).
			Updates(map[string]any{
				"cert_serial": issued.Cert.Serial,
				"update_by":   userID,
				"update_time": now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if err := tx.Model(&entity.SDWANNodeNetwork{}).
			Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
			Updates(map[string]any{
				"config_version": gorm.Expr("config_version + 1"),
				"update_by":      userID,
				"update_time":    now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}

		credential = &SDWANNodeCredential{
			NetworkID:   networkID,
			NodeID:      nodeID,
			Kind:        pki.KindNebula,
			Serial:      issued.Cert.Serial,
			Fingerprint: issued.Fingerprint,
			CertPEM:     issued.CertPEM,
			KeyPEM:      issued.KeyPEM,
			CAPEM:       issued.CAPEM,
			NotAfter:    issued.Cert.NotAfter,
		}
		for _, cidr := range expected {
			if pfx, perr := netip.ParsePrefix(cidr); perr == nil && pfx.Bits() == pfx.Addr().BitLen() {
				credential.VirtualIP = pfx.Addr().String()
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return credential, nil
}

// BlockSDWANNode 阻断节点：吊销全部 active 证书、释放 IP、绑定置 error。
//
// 阻断后节点不能重新入网（Submit 返回 ErrNodeBlocked），必须由管理员解除。
func (s *Service) BlockSDWANNode(ctx context.Context, nodeID uint64, reason string, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}
		if node.Status == "blocked" {
			// 幂等：阻断动作已完整执行过。
			return nil
		}
		if node.Status == "revoked" {
			return errs.ErrEnrollStageInvalid
		}

		reason = strings.TrimSpace(reason)
		if reason == "" {
			reason = "节点被管理员阻断"
		}

		if err := s.tearDownSDWANNode(ctx, tx, tenantID, nodeID, userID, reason, "error"); err != nil {
			return err
		}

		res := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", nodeID, tenantID).
			Updates(map[string]any{
				"status":      "blocked",
				"remark_info": reason,
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrNodeNotFound
		}
		return nil
	})
}

// RevokeSDWANNode 吊销节点并软删除。
//
// 与 Block 共用资产清理逻辑，但绑定置 left（节点已退网），随后软删除节点。
func (s *Service) RevokeSDWANNode(ctx context.Context, nodeID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	now := time.Now()

	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}

		if err := s.tearDownSDWANNode(ctx, tx, tenantID, nodeID, userID, "节点已吊销", "left"); err != nil {
			return err
		}

		res := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", nodeID, tenantID).
			Updates(map[string]any{
				"status":      "revoked",
				"deleted":     now.UnixMilli(),
				"update_by":   userID,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return errs.ErrNodeNotFound
		}
		return nil
	})
}

// resetSDWANNodeForReenroll 把已入网节点重置为可重新审批的状态。
//
// 触发场景：设备在本地平台「回滚到未注册」后重新注册并提交入网。此时控制面
// 仍保留同一 SN 的旧节点记录（online/offline），若不清理：
//   - 审批只接受 pending，节点永远无法重新审批 → 卡在“入网尚未就绪”；
//   - 旧证书、旧 Agent 令牌、旧虚拟 IP 绑定继续有效，存在越权风险。
//
// 处理内容：撤销旧证书（含数据面证书）、释放虚拟 IP、把网络绑定标记为 left、
// 吊销全部 active Agent 令牌，并清空入网记录中的领取标记。调用方负责把节点
// 状态改回 pending。
func (s *Service) resetSDWANNodeForReenroll(ctx context.Context, tx *gorm.DB, tenantID, nodeID uint64, now time.Time) error {
	keyring := s.PKIKeyring
	if keyring == nil {
		return sdwanRuntimeErr("PKI 密钥环")
	}

	var serials []string
	if err := tx.WithContext(ctx).Model(&entity.SDWANCert{}).
		Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "issued").
		Pluck("serial", &serials).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	pkiSvc := pki.New(tx, keyring)
	for _, serial := range serials {
		if err := pkiSvc.Revoke(ctx, tenantID, serial, "设备重新注册入网"); err != nil {
			return err
		}
	}

	// 释放虚拟 IP（绑定与分配可能覆盖不同网络）。
	var allocNetworks []uint64
	if err := tx.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("tenant_id = ? AND node_id = ?", tenantID, nodeID).
		Pluck("network_id", &allocNetworks).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if s.IPAM == nil {
		return sdwanRuntimeErr("IPAM")
	}
	ipamTx := s.IPAM.WithTx(tx)
	for _, networkID := range allocNetworks {
		if err := ipamTx.ReleaseByNode(ctx, networkID, nodeID); err != nil {
			return err
		}
	}

	if err := tx.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND node_id = ? AND status <> ?", tenantID, nodeID, "left").
		Updates(map[string]any{
			"status":         "left",
			"config_version": gorm.Expr("config_version + 1"),
			"update_time":    now,
		}).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}

	if err := tx.WithContext(ctx).Model(&entity.SDWANNodeToken{}).
		Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "active").
		Updates(map[string]any{
			"status":      "revoked",
			"revoked_at":  now,
			"update_time": now,
		}).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}

	// 历史入网记录标记为失效，避免旧记录被当作 ready 再次领取。
	if err := tx.WithContext(ctx).Model(&entity.SDWANEnrollment{}).
		Where("tenant_id = ? AND node_id = ? AND stage = ?", tenantID, nodeID, "ready").
		Updates(map[string]any{
			"stage":       "failed",
			"update_time": now,
		}).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 内部工具
// ---------------------------------------------------------------------------

// loadSDWANNode 按租户加载节点；跨租户一律视为不存在。
func (s *Service) loadSDWANNode(ctx context.Context, tenantID, nodeID uint64) (*entity.SDWANNode, error) {
	var node entity.SDWANNode
	err := s.Repo.DB.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", nodeID, tenantID).
		Take(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrNodeNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &node, nil
}

// loadSDWANNodeTx 事务内加载节点。
func loadSDWANNodeTx(ctx context.Context, tx *gorm.DB, tenantID, nodeID uint64) (*entity.SDWANNode, error) {
	var node entity.SDWANNode
	err := tx.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", nodeID, tenantID).
		Take(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrNodeNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &node, nil
}

// loadSDWANNetworkTx 事务内按租户加载虚拟网络。
func loadSDWANNetworkTx(ctx context.Context, tx *gorm.DB, tenantID, networkID uint64) (*entity.SDWANNetwork, error) {
	var net entity.SDWANNetwork
	err := tx.WithContext(ctx).
		Where("id = ? AND tenant_id = ?", networkID, tenantID).
		Take(&net).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrNetworkNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &net, nil
}

// sdwanNodeSNExists 判断 SN 是否已被占用。
//
// 使用 Unscoped 让软删除节点也算占用，与数据库唯一索引保持一致——否则会出现
// “查询说可用、插入却唯一键冲突”的不一致。
func sdwanNodeSNExists(ctx context.Context, db *gorm.DB, sn string, excludeID uint64) (bool, error) {
	q := db.WithContext(ctx).Unscoped().Model(&entity.SDWANNode{}).Where("sn = ?", sn)
	if excludeID > 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return false, errs.ErrDB.WithErr(err)
	}
	return count > 0, nil
}

// sdwanNodeStatus 归一化并校验节点状态字符串。
func sdwanNodeStatus(raw string) (string, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	_, ok := sdwanNodeStatuses[raw]
	return raw, ok
}

// validateSDWANNodePayload 校验节点请求中的长度与 IP 格式。
func validateSDWANNodePayload(req *SDWANNodeReq) error {
	fields := []struct {
		name string
		val  string
		max  int
	}{
		{"名称", req.Name, 128},
		{"序列号", req.SN, 128},
		{"主机名", req.Hostname, 128},
		{"架构", req.Arch, 32},
		{"操作系统", req.OS, 64},
		{"设备类型", req.DeviceType, 32},
		{"站点", req.Site, 128},
		{"位置", req.Location, 255},
		{"公网 IP", req.PublicIP, 64},
		{"管理 IP", req.MgmtIP, 64},
	}
	for _, f := range fields {
		if len(strings.TrimSpace(f.val)) > f.max {
			return errs.Invalid(fmt.Sprintf("%s长度不能超过 %d", f.name, f.max))
		}
	}
	if ip := strings.TrimSpace(req.PublicIP); ip != "" {
		if _, err := netip.ParseAddr(ip); err != nil {
			return errs.Invalid("公网 IP 格式不正确")
		}
	}
	if ip := strings.TrimSpace(req.MgmtIP); ip != "" {
		if _, err := netip.ParseAddr(ip); err != nil {
			return errs.Invalid("管理 IP 格式不正确")
		}
	}
	if tags := strings.TrimSpace(req.Tags); tags != "" && !json.Valid([]byte(tags)) {
		return errs.Invalid("标签必须是合法 JSON")
	}
	if attrs := strings.TrimSpace(req.Attributes); attrs != "" && !json.Valid([]byte(attrs)) {
		return errs.Invalid("属性必须是合法 JSON")
	}
	return nil
}

// validateSDWANEnrollmentPayload 校验 Agent 上报字段长度与 IP 格式。
func validateSDWANEnrollmentPayload(req *SDWANEnrollmentSubmitReq) error {
	fields := []struct {
		name string
		val  string
		max  int
	}{
		{"序列号", req.SN, 128},
		{"主机名", req.Hostname, 128},
		{"架构", req.Arch, 32},
		{"操作系统", req.OS, 64},
		{"设备类型", req.DeviceType, 32},
		{"公网 IP", req.PublicIP, 64},
	}
	for _, f := range fields {
		if len(strings.TrimSpace(f.val)) > f.max {
			return errs.Invalid(fmt.Sprintf("%s长度不能超过 %d", f.name, f.max))
		}
	}
	if ip := strings.TrimSpace(req.PublicIP); ip != "" {
		if _, err := netip.ParseAddr(ip); err != nil {
			return errs.Invalid("公网 IP 格式不正确")
		}
	}
	return nil
}

// sdwanEnrollmentNodeUpdates 生成 Agent 重试时需要刷新的节点字段。
func sdwanEnrollmentNodeUpdates(req *SDWANEnrollmentSubmitReq, now time.Time) map[string]any {
	updates := map[string]any{"update_time": now}
	if v := strings.TrimSpace(req.Hostname); v != "" {
		updates["hostname"] = v
	}
	if v := strings.TrimSpace(req.Arch); v != "" {
		updates["arch"] = v
	}
	if v := strings.TrimSpace(req.OS); v != "" {
		updates["os"] = v
	}
	if v := strings.TrimSpace(req.DeviceType); v != "" {
		updates["device_type"] = v
	}
	if v := strings.TrimSpace(req.PublicIP); v != "" {
		updates["public_ip"] = v
	}
	return updates
}

// loadSDWANEnrollmentToken 通过明文令牌定位令牌记录。
//
// 查询按哈希索引命中，随后仍用常量时间比较，避免任何基于比较时序的侧信道。
func (s *Service) loadSDWANEnrollmentToken(ctx context.Context, plain string) (uint64, *entity.SDWANEnrollmentToken, error) {
	hash := sdwanTokenHash(plain)
	var token entity.SDWANEnrollmentToken
	err := s.Repo.DB.WithContext(ctx).Where("token_hash = ?", hash).Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil, errs.ErrEnrollTokenInvalid
	}
	if err != nil {
		return 0, nil, errs.ErrDB.WithErr(err)
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(token.TokenHash)) != 1 {
		return 0, nil, errs.ErrEnrollTokenInvalid
	}
	return token.TenantID, &token, nil
}

// loadSDWANEnrollmentReplay 唯一键冲突后，尝试按幂等语义取回已完成入网记录。
func (s *Service) loadSDWANEnrollmentReplay(ctx context.Context, tenantID, tokenID uint64, sn string) (*SDWANEnrollmentResult, error) {
	var node entity.SDWANNode
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND sn = ?", tenantID, sn).
		Take(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	var enrollment entity.SDWANEnrollment
	err = s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND token_id = ? AND node_id = ? AND sn = ?", tenantID, tokenID, node.ID, sn).
		Order("id DESC").Take(&enrollment).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return &SDWANEnrollmentResult{Node: &node, Enrollment: &enrollment}, nil
}

// resolveSDWANApprovalBindings 计算本次审批要激活的节点-网络绑定。
//
// 显式传入 NetworkIDs 时按请求创建/复用绑定；否则只处理当前处于 joining 的绑定。
func (s *Service) resolveSDWANApprovalBindings(ctx context.Context, tx *gorm.DB, tenantID, nodeID uint64, req *SDWANApproveNodeReq, role string, userID uint64, now time.Time) ([]entity.SDWANNodeNetwork, error) {
	if len(req.NetworkIDs) > 0 {
		networkIDs, err := uniqueSDWANIDs(req.NetworkIDs)
		if err != nil {
			return nil, err
		}
		var nets []entity.SDWANNetwork
		if err := tx.WithContext(ctx).
			Where("tenant_id = ? AND id IN ?", tenantID, networkIDs).
			Find(&nets).Error; err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
		if len(nets) != len(networkIDs) {
			return nil, errs.ErrNetworkNotFound
		}

		bindings := make([]entity.SDWANNodeNetwork, 0, len(networkIDs))
		for _, networkID := range networkIDs {
			var binding entity.SDWANNodeNetwork
			qerr := tx.WithContext(ctx).
				Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
				Take(&binding).Error
			switch {
			case qerr == nil:
				// 已有绑定直接复用；角色以审批参数为准。
				if strings.TrimSpace(req.Role) != "" && binding.Role != role {
					if err := tx.Model(&entity.SDWANNodeNetwork{}).
						Where("id = ? AND tenant_id = ?", binding.ID, tenantID).
						Updates(map[string]any{"role": role, "update_by": userID, "update_time": now}).Error; err != nil {
						return nil, errs.ErrDB.WithErr(err)
					}
					binding.Role = role
				}
			case errors.Is(qerr, gorm.ErrRecordNotFound):
				binding = entity.SDWANNodeNetwork{
					Base: entity.Base{
						ID:         id.Next(),
						CreateBy:   userID,
						CreateTime: now,
						UpdateBy:   userID,
						UpdateTime: &now,
					},
					TenantID:  tenantID,
					NodeID:    nodeID,
					NetworkID: networkID,
					Role:      role,
					Status:    "joining",
				}
				if err := tx.Create(&binding).Error; err != nil {
					if isSDWANDuplicateErr(err) {
						// 并发创建同一绑定：重新读取即可。
						if err := tx.WithContext(ctx).
							Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
							Take(&binding).Error; err != nil {
							return nil, errs.ErrDB.WithErr(err)
						}
					} else {
						return nil, errs.ErrDB.WithErr(err)
					}
				}
			default:
				return nil, errs.ErrDB.WithErr(qerr)
			}
			bindings = append(bindings, binding)
		}
		return bindings, nil
	}

	var bindings []entity.SDWANNodeNetwork
	if err := tx.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "joining").
		Order("id ASC").Find(&bindings).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	return bindings, nil
}

// resolveSDWANVirtualIP 解析绑定使用的虚拟地址。
//
// 优先级：绑定上的 VirtualIP > 该节点在该网络已分配的地址 > 空。
// 空值由调用方跳过 Nebula 签发并记录备注。
func (s *Service) resolveSDWANVirtualIP(ctx context.Context, tx *gorm.DB, tenantID, nodeID uint64, binding *entity.SDWANNodeNetwork) (string, error) {
	if vip := strings.TrimSpace(binding.VirtualIP); vip != "" {
		return vip, nil
	}
	var alloc entity.SDWANIPAllocation
	err := tx.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND node_id = ? AND status = ?", tenantID, binding.NetworkID, nodeID, "allocated").
		Order("id DESC").Take(&alloc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", errs.ErrDB.WithErr(err)
	}
	return strings.TrimSpace(alloc.IP), nil
}

// allocateSDWANNodeVIP 确保节点在指定虚拟网络拥有可用于签发证书的虚拟地址。
//
// 优先级：绑定/历史分配 > 在已发布的虚拟子网中自动分配；没有可用子网时按网络网段
// 自动创建默认虚拟子网。审批链路必须保证虚拟地址存在，否则无法签发 Nebula 证书。
func (s *Service) allocateSDWANNodeVIP(ctx context.Context, tx *gorm.DB, tenantID, nodeID uint64, net *entity.SDWANNetwork, binding *entity.SDWANNodeNetwork) (string, error) {
	vip, err := s.resolveSDWANVirtualIP(ctx, tx, tenantID, nodeID, binding)
	if err != nil || vip != "" {
		return vip, err
	}
	if s.IPAM == nil {
		return "", errs.Invalid("IPAM 未初始化，无法分配节点虚拟 IP")
	}
	subnet, err := s.ensureSDWANDefaultSubnet(ctx, tx, tenantID, net)
	if err != nil {
		return "", err
	}
	ip, err := s.IPAM.WithTx(tx).Allocate(ctx, tenantID, net.ID, subnet.ID, nodeID)
	if err != nil {
		return "", err
	}
	if err := tx.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
		Where("id = ? AND tenant_id = ?", binding.ID, tenantID).
		Updates(map[string]any{
			"subnet_id":   subnet.ID,
			"virtual_ip":  ip,
			"update_time": time.Now(),
		}).Error; err != nil {
		return "", errs.ErrDB.WithErr(err)
	}
	binding.SubnetID = subnet.ID
	binding.VirtualIP = ip
	return ip, nil
}

// ensureSDWANDefaultSubnet 查找网络下已发布启用的虚拟子网；不存在时自动创建默认子网。
//
// 自动子网优先按 /24 切分（网络本身更小时直接使用网络网段），跳过与既有子网重叠的块。
func (s *Service) ensureSDWANDefaultSubnet(ctx context.Context, tx *gorm.DB, tenantID uint64, net *entity.SDWANNetwork) (*entity.SDWANSubnet, error) {
	var subnet entity.SDWANSubnet
	err := tx.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND kind = ? AND status = ? AND published = ?",
			tenantID, net.ID, sdwanSubnetKindDefault, 1, true).
		Order("id ASC").Take(&subnet).Error
	if err == nil {
		return &subnet, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrDB.WithErr(err)
	}

	netPrefix, err := parseSDWANIPv4Prefix(net.CIDR, "网络网段")
	if err != nil {
		return nil, err
	}
	targetBits := 24
	if netPrefix.Bits() >= targetBits {
		targetBits = netPrefix.Bits()
	}
	blocks := 1 << (targetBits - netPrefix.Bits())
	if blocks > 1024 {
		blocks = 1024
	}
	for i := 0; i < blocks; i++ {
		candidate, ok := sdwanIPv4Block(netPrefix, targetBits, i)
		if !ok {
			break
		}
		if err := s.validateSubnetOverlap(ctx, tx, tenantID, net.ID, candidate, 0); err != nil {
			if errors.Is(err, errs.ErrSubnetOverlap) {
				continue
			}
			return nil, err
		}
		gateway, err := normalizeSDWANGateway(candidate, "")
		if err != nil {
			return nil, err
		}
		now := time.Now()
		sub := &entity.SDWANSubnet{
			Base: entity.Base{
				ID:         id.Next(),
				CreateTime: now,
				UpdateTime: &now,
				Remark:     "审批时自动创建",
			},
			TenantID:  tenantID,
			NetworkID: net.ID,
			Name:      "默认子网",
			CIDR:      candidate.String(),
			Gateway:   gateway,
			Kind:      sdwanSubnetKindDefault,
			Status:    1,
			Published: true,
		}
		if err := tx.WithContext(ctx).Create(sub).Error; err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
		return sub, nil
	}
	return nil, errs.Invalid("虚拟网络内没有可用的子网地址空间")
}

// sdwanIPv4Block 在网络前缀内按 targetBits 切块，返回第 index 个块。
func sdwanIPv4Block(netPrefix netip.Prefix, targetBits, index int) (netip.Prefix, bool) {
	if !netPrefix.Addr().Is4() || targetBits < netPrefix.Bits() || targetBits > 32 || index < 0 {
		return netip.Prefix{}, false
	}
	if index >= 1<<(targetBits-netPrefix.Bits()) {
		return netip.Prefix{}, false
	}
	base := netPrefix.Masked().Addr().As4()
	start := binary.BigEndian.Uint32(base[:])
	step := uint32(1) << (32 - targetBits)
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], start+uint32(index)*step)
	return netip.PrefixFrom(netip.AddrFrom4(b), targetBits), true
}

// sdwanHostPrefix 把虚拟地址转成 Nebula 地址段。
//
// 裸 IP 一律 /32（IPv6 为 /128），与“VirtualIP/32”约定一致；已带前缀的值
// 保留其掩码语义（管理员可能显式配置网段）。
func sdwanHostPrefix(vip string) (string, error) {
	vip = strings.TrimSpace(vip)
	if vip == "" {
		return "", errs.Invalid("虚拟 IP 不能为空")
	}
	if strings.Contains(vip, "/") {
		p, err := netip.ParsePrefix(vip)
		if err != nil {
			return "", errs.Invalid("虚拟 IP 格式不正确")
		}
		return p.Masked().String(), nil
	}
	addr, err := netip.ParseAddr(vip)
	if err != nil {
		return "", errs.Invalid("虚拟 IP 格式不正确")
	}
	return netip.PrefixFrom(addr, addr.BitLen()).String(), nil
}

// tearDownSDWANNode 清理节点资产：吊销证书、释放 IP、更新绑定状态。
//
// 必须在调用方事务内执行，保证“吊销—释放—状态”整体原子性。
func (s *Service) tearDownSDWANNode(ctx context.Context, tx *gorm.DB, tenantID, nodeID, userID uint64, reason, nnStatus string) error {
	keyring := s.PKIKeyring
	if keyring == nil {
		return sdwanRuntimeErr("PKI 密钥环")
	}

	var serials []string
	if err := tx.WithContext(ctx).Model(&entity.SDWANCert{}).
		Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "issued").
		Pluck("serial", &serials).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	pkiSvc := pki.New(tx, keyring)
	for _, serial := range serials {
		if err := pkiSvc.Revoke(ctx, tenantID, serial, reason); err != nil {
			return err
		}
	}

	// 绑定与 IP 分配可能覆盖不同网络，取并集逐个释放。
	var bindingNetworks []uint64
	if err := tx.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND node_id = ?", tenantID, nodeID).
		Pluck("network_id", &bindingNetworks).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	var allocNetworks []uint64
	if err := tx.WithContext(ctx).Model(&entity.SDWANIPAllocation{}).
		Where("tenant_id = ? AND node_id = ?", tenantID, nodeID).
		Pluck("network_id", &allocNetworks).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if s.IPAM == nil {
		return sdwanRuntimeErr("IPAM")
	}
	ipamTx := s.IPAM.WithTx(tx)
	seen := make(map[uint64]struct{}, len(bindingNetworks)+len(allocNetworks))
	for _, id := range append(bindingNetworks, allocNetworks...) {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if err := ipamTx.ReleaseByNode(ctx, id, nodeID); err != nil {
			return err
		}
	}

	now := time.Now()
	if err := tx.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND node_id = ?", tenantID, nodeID).
		Updates(map[string]any{
			"status":         nnStatus,
			"config_version": gorm.Expr("config_version + 1"),
			"update_by":      userID,
			"update_time":    now,
		}).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}

	// 同步撤销该节点全部 active 令牌：节点已删除/阻断/吊销后，旧令牌不应
	// 继续以“有效令牌”的姿态存在。Agent 侧仍会先按节点状态得到 70103/70106，
	// 因此不影响 Agent 停止数据面的语义。
	if err := tx.WithContext(ctx).Model(&entity.SDWANNodeToken{}).
		Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "active").
		Updates(map[string]any{
			"status":      "revoked",
			"revoked_at":  now,
			"update_by":   userID,
			"update_time": now,
		}).Error; err != nil {
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 令牌 / ID 工具
// ---------------------------------------------------------------------------

// randomSDWANToken 生成 32 字节随机令牌并 hex 编码（64 字符）。
func randomSDWANToken() (string, error) {
	buf := make([]byte, sdwanEnrollTokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成入网令牌失败: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// sdwanTokenHash 计算令牌的 SHA-256 哈希（hex）。
func sdwanTokenHash(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// encodeSDWANIDs 把 ID 列表编码为逗号分隔字符串。
func encodeSDWANIDs(ids []uint64) string {
	if len(ids) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ids))
	for _, v := range ids {
		parts = append(parts, strconv.FormatUint(v, 10))
	}
	return strings.Join(parts, ",")
}

// uniqueSDWANIDs 去重并过滤 0；同时保持输入顺序。
func uniqueSDWANIDs(ids []uint64) ([]uint64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[uint64]struct{}, len(ids))
	out := make([]uint64, 0, len(ids))
	for _, v := range ids {
		if v == 0 {
			return nil, errs.Invalid("网络 ID 不能为 0")
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out, nil
}

// SetSDWANNodeNetworkRole 调整节点在某虚拟网络中的角色（member/relay/lighthouse）。
//
// 角色只在审批时写入绑定，缺少本方法时节点一旦以 member 上线便无法再成为灯塔，
// 整个网络会因「没有可用灯塔节点」而无法编译任何非灯塔配置。变更成功后把绑定
// 的 config_version 加一，节点下一轮拉配置会立即拿到新配置（灯塔 / 非灯塔）。
func (s *Service) SetSDWANNodeNetworkRole(ctx context.Context, nodeID, networkID uint64, role string, p *principal.Info) error {
	role = strings.TrimSpace(role)
	if _, ok := sdwanNodeRoles[role]; !ok {
		return errs.Invalid("节点角色必须是 member、relay 或 lighthouse 之一")
	}
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)

	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}
		if node.Status == "blocked" {
			return errs.ErrNodeBlocked
		}
		if node.Status == "revoked" {
			return errs.ErrEnrollStageInvalid
		}
		network, err := loadSDWANNetworkTx(ctx, tx, tenantID, networkID)
		if err != nil {
			return err
		}
		if role == "lighthouse" && !network.Lighthouse {
			return errs.Invalid("该虚拟网络未启用灯塔能力，不能把节点设为灯塔")
		}
		var binding entity.SDWANNodeNetwork
		qerr := tx.Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
			Take(&binding).Error
		if errors.Is(qerr, gorm.ErrRecordNotFound) {
			return errs.ErrNodeNetworkNotFound
		}
		if qerr != nil {
			return errs.ErrDB.WithErr(qerr)
		}
		if binding.Status == "left" {
			return errs.ErrNodeNetworkNotFound
		}
		if binding.Role != role {
			if err := tx.Model(&entity.SDWANNodeNetwork{}).
				Where("id = ? AND tenant_id = ?", binding.ID, tenantID).
				Updates(map[string]any{
					"role":           role,
					"config_version": gorm.Expr("config_version + 1"),
					"update_by":      userID,
					"update_time":    time.Now(),
				}).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
		}
		return nil
	})
}

// SetSDWANNodeForcedRelay 配置/清除节点的强制中继（指标 18）。
//
// relayNodeID=0 表示恢复为“控制器通告的全部可用中继”；非 0 时必须是对应
// 网络中已激活且拥有虚拟 IP 的 relay 节点。写入 options.forcedRelayNodeId
// 并递增 config_version，Agent 在下一次心跳拉取新配置后生效。
func (s *Service) SetSDWANNodeForcedRelay(ctx context.Context, nodeID, networkID, relayNodeID uint64, p *principal.Info) error {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	if relayNodeID == nodeID {
		return errs.Invalid("不能把节点自身设为强制中继")
	}
	return s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}
		if node.Status == "blocked" {
			return errs.ErrNodeBlocked
		}
		if node.Status == "revoked" {
			return errs.ErrEnrollStageInvalid
		}
		var binding entity.SDWANNodeNetwork
		qerr := tx.Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, nodeID, networkID).
			Take(&binding).Error
		if errors.Is(qerr, gorm.ErrRecordNotFound) {
			return errs.ErrNodeNetworkNotFound
		}
		if qerr != nil {
			return errs.ErrDB.WithErr(qerr)
		}
		if binding.Status == "left" {
			return errs.ErrNodeNetworkNotFound
		}
		if relayNodeID > 0 {
			var relay entity.SDWANNodeNetwork
			rerr := tx.Where("tenant_id = ? AND node_id = ? AND network_id = ? AND role = ? AND status = ?",
				tenantID, relayNodeID, networkID, "relay", "active").Take(&relay).Error
			if errors.Is(rerr, gorm.ErrRecordNotFound) || (rerr == nil && strings.TrimSpace(relay.VirtualIP) == "") {
				return errs.Invalid("指定的中继节点在该网络中不可用（需已激活且已分配虚拟 IP）")
			}
			if rerr != nil {
				return errs.ErrDB.WithErr(rerr)
			}
		}
		options := map[string]any{}
		if raw := strings.TrimSpace(binding.Options); raw != "" && raw != "null" {
			if err := json.Unmarshal([]byte(raw), &options); err != nil {
				return errs.Invalid("节点网络绑定 options 不是合法 JSON")
			}
		}
		if relayNodeID > 0 {
			options["forcedRelayNodeId"] = strconv.FormatUint(relayNodeID, 10)
		} else {
			delete(options, "forcedRelayNodeId")
		}
		encoded, _ := json.Marshal(options)
		return tx.Model(&entity.SDWANNodeNetwork{}).
			Where("id = ? AND tenant_id = ?", binding.ID, tenantID).
			Updates(map[string]any{
				"options":        string(encoded),
				"config_version": gorm.Expr("config_version + 1"),
				"update_by":      userID,
				"update_time":    time.Now(),
			}).Error
	})
}
