package service

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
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
// WS2-2a：Agent 长期令牌、审批凭据一次性领取、心跳
//
// 凭证模型：
//   * 入网令牌（ztp）只在入网提交阶段使用，审批后仍可能因次数耗尽而失效，
//     因此不能作为 Agent 的长期身份；
//   * 审批完成后由 Agent 凭“入网令牌 + SN”领取一次凭据与长期 Agent 令牌，
//     sdwan_node_token 仅保存哈希，明文只在本次响应中出现；
//   * 领取通过 claimed_at 条件更新保证一次性，重复领取返回 ErrEnrollClaimed。
//
// 安全约束：
//   * 所有查询都以令牌/主体推导出的租户绑定，不做跨租户查找；
//   * 心跳绝不把 blocked/revoked 节点改回 online；
//   * 任何失败都返回统一错误码，不向外部泄露节点是否存在等细节。
// ---------------------------------------------------------------------------

const (
	// sdwanAgentTokenTTL Agent 长期令牌默认有效期（365 天）。
	sdwanAgentTokenTTL = 365 * 24 * time.Hour
	// sdwanAgentTokenBytes 令牌随机字节数：256 bit。
	sdwanAgentTokenBytes = 32
)

// SDWANAgentTokenIssued 长期令牌签发结果（明文只出现一次）。
type SDWANAgentTokenIssued struct {
	Token      *entity.SDWANNodeToken `json:"token"`
	PlainToken string                 `json:"plainToken"`
}

// SDWANAgentTokenReq 管理员轮换 Agent 令牌参数。
type SDWANAgentTokenReq struct {
	Name          string `json:"name" binding:"max=128"`
	ExpiresInDays int    `json:"expiresInDays"`
}

// SDWANClaimRearmReq 重新发放领取机会参数。
//
// TokenID 为空时自动签发一枚新的 ZTP 令牌；指定时复用该租户下已有的有效令牌。
type SDWANClaimRearmReq struct {
	TokenID uint64 `json:"tokenId,string"`
}

// SDWANClaimRearmResult 重新领取结果。
//
// EnrollmentToken 仅在自动签发新 ZTP 令牌时返回，且明文只出现这一次。
type SDWANClaimRearmResult struct {
	Node            *entity.SDWANNode           `json:"node"`
	Enrollment      *entity.SDWANEnrollment     `json:"enrollment"`
	EnrollmentToken *SDWANEnrollmentTokenIssued `json:"enrollmentToken,omitempty"`
}

// HashAgentToken 计算 Agent 令牌的 SHA-256 哈希（hex）。
//
// 导出给中间件与测试复用，避免哈希算法在多处漂移。
func HashAgentToken(plain string) string { return sdwanTokenHash(plain) }

// sdwanAgentTokenHint 生成令牌提示：前后各 4 位，中间固定掩码。
func sdwanAgentTokenHint(plain string) string {
	if len(plain) < 8 {
		return "****"
	}
	return plain[:4] + "****" + plain[len(plain)-4:]
}

// ---------------------------------------------------------------------------
// 公开：入网状态
// ---------------------------------------------------------------------------

// SDWANEnrollStatus 查询某次入网的阶段与领取状态。
//
// 凭入网令牌识别租户，因此只能看到该令牌所属租户下同一 SN 的记录。
func (s *Service) SDWANEnrollStatus(ctx context.Context, req *SDWANEnrollStatusReq) (*SDWANEnrollStatusResult, error) {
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

	tenantID, token, err := s.loadSDWANEnrollmentToken(ctx, plain)
	if err != nil {
		return nil, err
	}
	// 吊销/过期的令牌不再提供状态，避免其继续被当作有效身份探测。
	if token.Status == "revoked" || token.Status == "expired" {
		return nil, errs.ErrEnrollTokenInvalid
	}
	// 签名与防重放：开关开启时必须校验通过，且 nonce 未被占用。
	if err := s.verifySDWANEnrollSignature(ctx, plain, http.MethodPost, sdwanEnrollPathStatus,
		req.Timestamp, req.Nonce, req.Signature, sn); err != nil {
		return nil, err
	}

	var enr entity.SDWANEnrollment
	qerr := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND token_id = ? AND sn = ?", tenantID, token.ID, sn).
		Order("id DESC").Take(&enr).Error
	if errors.Is(qerr, gorm.ErrRecordNotFound) {
		// 与“令牌无效”返回同一错误，避免通过状态接口枚举令牌/SN。
		return nil, errs.ErrEnrollTokenInvalid
	}
	if qerr != nil {
		return nil, errs.ErrDB.WithErr(qerr)
	}

	node, err := s.loadSDWANNode(ctx, tenantID, enr.NodeID)
	if err != nil {
		return nil, err
	}
	return &SDWANEnrollStatusResult{
		NodeID:     node.ID,
		SN:         enr.SN,
		Stage:      enr.Stage,
		Claimed:    enr.ClaimedAt != nil,
		ClaimedAt:  enr.ClaimedAt,
		NodeStatus: node.Status,
		Ready:      enr.Stage == "ready" && node.Status == "online",
		Message:    sdwanEnrollStageMessage(enr.Stage, enr.ClaimedAt != nil),
	}, nil
}

// sdwanEnrollStageMessage 返回面向 Agent 的阶段提示（不含内部细节）。
func sdwanEnrollStageMessage(stage string, claimed bool) string {
	switch stage {
	case "requested", "verified", "certified":
		return "等待管理员审批"
	case "waiting":
		return "等待安全检查点完成"
	case "ready":
		if claimed {
			return "入网凭据已领取，如需重新领取请联系管理员"
		}
		return "审批完成，可领取入网凭据"
	case "failed":
		return "入网失败，请联系管理员"
	default:
		return "入网处理中"
	}
}

// ---------------------------------------------------------------------------
// 公开：一次性领取凭据
// ---------------------------------------------------------------------------

// ClaimSDWANEnrollment 凭入网令牌领取证照材料与长期 Agent 令牌。
//
// 一次性语义通过条件 UPDATE（stage='ready' AND claimed_at IS NULL）实现：
// 并发领取只有一条能成功，其余返回 ErrEnrollClaimed。领取失败时事务回滚，
// 不会出现“已标记领取但令牌未签发”的中间态。
func (s *Service) ClaimSDWANEnrollment(ctx context.Context, req *SDWANEnrollClaimReq, clientIP string) (*SDWANEnrollClaimResult, error) {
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

	keyring := s.PKIKeyring
	if keyring == nil {
		return nil, sdwanRuntimeErr("PKI 密钥环")
	}

	tenantID, token, err := s.loadSDWANEnrollmentToken(ctx, plain)
	if err != nil {
		return nil, err
	}
	// 已被管理员吊销/过期的入网令牌不得继续领取；次数耗尽不影响（提交阶段已消耗完）。
	if token.Status == "revoked" || token.Status == "expired" {
		return nil, errs.ErrEnrollTokenInvalid
	}
	// 签名与防重放：开关开启时必须校验通过，且 nonce 未被占用。
	if err := s.verifySDWANEnrollSignature(ctx, plain, http.MethodPost, sdwanEnrollPathClaim,
		req.Timestamp, req.Nonce, req.Signature, sn); err != nil {
		return nil, err
	}

	now := time.Now()
	clientIP = strings.TrimSpace(clientIP)
	var result *SDWANEnrollClaimResult

	err = s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var enr entity.SDWANEnrollment
		qerr := tx.WithContext(ctx).
			Where("tenant_id = ? AND token_id = ? AND sn = ?", tenantID, token.ID, sn).
			Order("id DESC").Take(&enr).Error
		if errors.Is(qerr, gorm.ErrRecordNotFound) {
			return errs.ErrEnrollTokenInvalid
		}
		if qerr != nil {
			return errs.ErrDB.WithErr(qerr)
		}

		// 条件更新即“认领”：只有 ready 且未领取的记录能成功。
		res := tx.Model(&entity.SDWANEnrollment{}).
			Where("id = ? AND tenant_id = ? AND stage = ? AND claimed_at IS NULL", enr.ID, tenantID, "ready").
			Updates(map[string]any{
				"claimed_at":  now,
				"claimed_ip":  clientIP,
				"update_time": now,
			})
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			var fresh entity.SDWANEnrollment
			if err := tx.WithContext(ctx).
				Where("id = ? AND tenant_id = ?", enr.ID, tenantID).
				Take(&fresh).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
			if fresh.Stage != "ready" {
				return errs.ErrEnrollNotReady
			}
			return errs.ErrEnrollClaimed
		}

		node, err := loadSDWANNodeTx(ctx, tx, tenantID, enr.NodeID)
		if err != nil {
			return err
		}
		switch node.Status {
		case "blocked":
			return errs.ErrNodeBlocked
		case "revoked":
			return errs.ErrEnrollStageInvalid
		}

		// 领取成功即视为节点上线：首次领取通常发生在审批后、Agent 首次启动时。
		if err := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", node.ID, tenantID).
			Updates(map[string]any{
				"status":      "online",
				"last_seen":   now,
				"update_time": now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		node.Status = "online"

		pkiSvc := pki.New(tx, keyring)
		credentials, mgmt, err := s.collectSDWANNodeCredentials(ctx, tx, pkiSvc, tenantID, node)
		if err != nil {
			return err
		}

		// 签发长期 Agent 令牌：明文只在本响应出现，落库仅哈希与提示。
		plainToken, err := randomSDWANToken()
		if err != nil {
			return errs.ErrInternal.WithErr(err)
		}
		expires := now.Add(sdwanAgentTokenTTL)
		agentToken := &entity.SDWANNodeToken{
			Base: entity.Base{
				ID:         id.Next(),
				CreateTime: now,
				UpdateTime: &now,
			},
			TenantID:  tenantID,
			NodeID:    node.ID,
			Name:      "agent-" + node.SN,
			TokenHash: sdwanTokenHash(plainToken),
			TokenHint: sdwanAgentTokenHint(plainToken),
			Status:    "active",
			ExpiresAt: &expires,
		}
		if err := tx.Create(agentToken).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}

		result = &SDWANEnrollClaimResult{
			TenantID:     tenantID,
			NodeID:       node.ID,
			SN:           node.SN,
			Stage:        "ready",
			AgentToken:   plainToken,
			TokenExpires: &expires,
			Credentials:  credentials,
			Mgmt:         mgmt,
			DeviceID:     node.DeviceID,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 管理通道 mTLS：领取响应下发专用管理地址与服务端 CA，Agent 落盘后改用
	// HTTPS + 客户端证书访问 /agent/*（指标 12）。
	if s.Cfg != nil && s.Cfg.SDWAN.Controller.MTLS.Enabled && result != nil {
		result.MgmtURL = strings.TrimRight(s.Cfg.SDWAN.Controller.MTLS.PublicURL, "/")
		result.ControllerCA = s.sdwanControllerTLSCA()
	}
	if result != nil {
		result.Authorization = s.SDWANAgentAuthorizationInfo(ctx, result.TenantID, result.NodeID, result.DeviceID)
	}
	return result, nil
}

// sdwanControllerTLSCA 读取控制器管理通道服务端 CA（启用 mTLS 时有效）。
func (s *Service) sdwanControllerTLSCA() string {
	m := s.Cfg.SDWAN.Controller.MTLS
	if m.ServerCAFile != "" {
		if raw, err := os.ReadFile(m.ServerCAFile); err == nil {
			return string(raw)
		}
	}
	path := filepath.Join(s.Cfg.SDWAN.DataDir, "controller-mtls", "ca.crt")
	if raw, err := os.ReadFile(path); err == nil {
		return string(raw)
	}
	return ""
}

// collectSDWANNodeCredentials 汇总节点当前有效的证书材料，并解密私钥。
//
// 数据面证书按网络返回，管理通道证书单独返回；均只返回 status=issued 的记录。
func (s *Service) collectSDWANNodeCredentials(ctx context.Context, tx *gorm.DB, pkiSvc *pki.Service, tenantID uint64, node *entity.SDWANNode) ([]SDWANNodeCredential, *SDWANNodeCredential, error) {
	// 证书网段协商（自愈）：早期版本只把节点 VIP /32 写进数据面证书，Nebula 会以
	// "tun.routes ... not contained within the configured vpn networks" 崩溃循环。
	// 发放凭据前按当前网络/子网重新推导期望网段，不一致则重签，Agent 重新领取即恢复。
	var certs []entity.SDWANCert
	if err := tx.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, node.ID, "issued").
		Order("id ASC").Find(&certs).Error; err != nil {
		return nil, nil, errs.ErrDB.WithErr(err)
	}
	reissued := make(map[string]*SDWANNodeCredential)
	for i := range certs {
		if certs[i].Kind != pki.KindNebula {
			continue
		}
		expected, err := s.sdwanNodeExpectedCertNetworks(ctx, tx, tenantID, certs[i].NetworkID, node.ID)
		if err != nil {
			return nil, nil, err
		}
		if len(expected) == 0 || !sdwanNodeCertNeedsReissue(certs[i].CertPEM, expected) {
			continue
		}
		cred, err := sdwanReissuedNodeCredential(ctx, tx, pkiSvc, tenantID, node, &certs[i], expected, pki.DefaultLeafLifetime)
		if err != nil {
			return nil, nil, err
		}
		reissued[certs[i].Serial] = cred
		// 节点当前生效的数据面证书序列号需指向新证书，否则控制台展示、令牌/
		// 吊销等按序列号定位的逻辑会继续引用已标 renewed 的旧记录。
		if err := tx.WithContext(ctx).Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ?", node.ID, tenantID).
			Update("cert_serial", cred.Serial).Error; err != nil {
			return nil, nil, errs.ErrDB.WithErr(err)
		}
		// 绑定配置版本 +1，触发 Agent 重新拉取配置并重启 Nebula。
		if err := tx.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
			Where("tenant_id = ? AND node_id = ? AND network_id = ?", tenantID, node.ID, certs[i].NetworkID).
			Updates(map[string]any{
				"config_version": gorm.Expr("config_version + 1"),
				"update_time":    time.Now(),
			}).Error; err != nil {
			return nil, nil, errs.ErrDB.WithErr(err)
		}
	}

	credentials := make([]SDWANNodeCredential, 0, len(certs))
	var mgmt *SDWANNodeCredential
	for i := range certs {
		cert := certs[i]
		if cred, ok := reissued[cert.Serial]; ok {
			credentials = append(credentials, *cred)
			continue
		}
		keyPEM, err := pkiSvc.PrivateKeyPEM(ctx, tenantID, cert.Serial)
		if err != nil {
			return nil, nil, err
		}
		caPEM, err := pkiSvc.CAPEM(ctx, tenantID, cert.NetworkID)
		if err != nil {
			return nil, nil, err
		}

		credential := SDWANNodeCredential{
			NetworkID:   cert.NetworkID,
			NodeID:      node.ID,
			Kind:        cert.Kind,
			Serial:      cert.Serial,
			Fingerprint: cert.Fingerprint,
			CertPEM:     cert.CertPEM,
			KeyPEM:      keyPEM,
			CAPEM:       caPEM,
			NotAfter:    cert.NotAfter,
		}
		if cert.Kind == pki.KindMgmt {
			mgmt = &credential
			continue
		}
		if cert.Kind == pki.KindNebula {
			vip, err := s.resolveSDWANVirtualIP(ctx, tx, tenantID, node.ID, &entity.SDWANNodeNetwork{NetworkID: cert.NetworkID})
			if err != nil {
				return nil, nil, err
			}
			credential.VirtualIP = vip
		}
		credentials = append(credentials, credential)
	}
	return credentials, mgmt, nil
}

// ---------------------------------------------------------------------------
// 管理员：轮换 Agent 令牌 / 重新发放领取机会
// ---------------------------------------------------------------------------

// RotateSDWANNodeAgentToken 轮换节点 Agent 令牌：吊销全部旧令牌后签发一枚新令牌。
//
// 明文只在本次响应出现；旧令牌立即失效，Agent 必须重新保存新令牌。
func (s *Service) RotateSDWANNodeAgentToken(ctx context.Context, nodeID uint64, req *SDWANAgentTokenReq, p *principal.Info) (*SDWANAgentTokenIssued, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	if req == nil {
		req = &SDWANAgentTokenReq{}
	}
	expiresInDays := req.ExpiresInDays
	if expiresInDays < 0 {
		return nil, errs.Invalid("令牌有效期不能为负数")
	}
	if expiresInDays == 0 {
		expiresInDays = int(sdwanAgentTokenTTL / (24 * time.Hour))
	}
	now := time.Now()

	var result *SDWANAgentTokenIssued
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}
		switch node.Status {
		case "blocked":
			return errs.ErrNodeBlocked
		case "revoked":
			return errs.ErrEnrollStageInvalid
		}

		// 旧令牌全部吊销；即使 Agent 仍持有旧值也无法继续访问。
		if err := tx.Model(&entity.SDWANNodeToken{}).
			Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "active").
			Updates(map[string]any{
				"status":      "revoked",
				"revoked_at":  now,
				"update_by":   userID,
				"update_time": now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}

		plainToken, err := randomSDWANToken()
		if err != nil {
			return errs.ErrInternal.WithErr(err)
		}
		expires := now.Add(time.Duration(expiresInDays) * 24 * time.Hour)
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = "agent-" + node.SN
		}
		token := &entity.SDWANNodeToken{
			Base: entity.Base{
				ID:         id.Next(),
				CreateBy:   userID,
				CreateTime: now,
				UpdateBy:   userID,
				UpdateTime: &now,
			},
			TenantID:  tenantID,
			NodeID:    nodeID,
			Name:      name,
			TokenHash: sdwanTokenHash(plainToken),
			TokenHint: sdwanAgentTokenHint(plainToken),
			Status:    "active",
			ExpiresAt: &expires,
		}
		if err := tx.Create(token).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		result = &SDWANAgentTokenIssued{Token: token, PlainToken: plainToken}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// RearmSDWANNodeClaim 重新发放一次领取机会（例如 Agent 丢失了首次领取的凭据）。
//
// 处理内容：
//  1. 清空最近一条 ready enrollment 的 claimed_at / claimed_ip；
//  2. 将其指向一枚新的 ZTP 令牌（自动签发）或请求体指定的有效令牌，
//     旧入网令牌对应的领取链接随即失效；
//  3. 吊销该节点当前全部 Agent 令牌，避免旧令牌在重新领取后仍然有效。
//
// 操作幂等：重复调用会再次签发令牌并清空 claimed_at。
func (s *Service) RearmSDWANNodeClaim(ctx context.Context, nodeID uint64, req *SDWANClaimRearmReq, p *principal.Info) (*SDWANClaimRearmResult, error) {
	tenantID := sdwanTenantID(p)
	userID := sdwanUserID(p)
	if req == nil {
		req = &SDWANClaimRearmReq{}
	}
	now := time.Now()

	var result *SDWANClaimRearmResult
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		node, err := loadSDWANNodeTx(ctx, tx, tenantID, nodeID)
		if err != nil {
			return err
		}

		var enr entity.SDWANEnrollment
		qerr := tx.WithContext(ctx).
			Where("tenant_id = ? AND node_id = ? AND stage = ?", tenantID, nodeID, "ready").
			Order("id DESC").Take(&enr).Error
		if errors.Is(qerr, gorm.ErrRecordNotFound) {
			return errs.ErrEnrollNotReady
		}
		if qerr != nil {
			return errs.ErrDB.WithErr(qerr)
		}

		var issued *SDWANEnrollmentTokenIssued
		tokenID := req.TokenID
		if tokenID == 0 {
			// 自动签发新 ZTP 令牌：绑定节点当前所在网络，便于重新入网时沿用绑定。
			var networkIDs []uint64
			if err := tx.WithContext(ctx).Model(&entity.SDWANNodeNetwork{}).
				Where("tenant_id = ? AND node_id = ? AND status <> ?", tenantID, nodeID, "left").
				Pluck("network_id", &networkIDs).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
			networkIDs, err = uniqueSDWANIDs(networkIDs)
			if err != nil {
				return err
			}
			plain, err := randomSDWANToken()
			if err != nil {
				return errs.ErrInternal.WithErr(err)
			}
			ttl := sdwanDefaultEnrollmentTTL
			if s.Cfg != nil && s.Cfg.SDWAN.EnrollmentTTL > 0 {
				ttl = s.Cfg.SDWAN.EnrollmentTTL
			}
			if ttl > sdwanMaxEnrollmentTTL {
				ttl = sdwanMaxEnrollmentTTL
			}
			expiresAt := now.Add(ttl)
			hint := plain
			if len(hint) > 6 {
				hint = hint[len(hint)-6:]
			}
			token := &entity.SDWANEnrollmentToken{
				Base: entity.Base{
					ID:         id.Next(),
					CreateBy:   userID,
					CreateTime: now,
					UpdateBy:   userID,
					UpdateTime: &now,
				},
				TenantID:   tenantID,
				Name:       "rearm-" + node.SN,
				TokenHash:  sdwanTokenHash(plain),
				TokenHint:  hint,
				NodeHint:   node.SN,
				NetworkIDs: encodeSDWANIDs(networkIDs),
				Role:       "member",
				MaxUses:    1,
				ExpiresAt:  &expiresAt,
				Status:     "active",
			}
			if err := tx.Create(token).Error; err != nil {
				return errs.ErrDB.WithErr(err)
			}
			tokenID = token.ID
			issued = &SDWANEnrollmentTokenIssued{Token: token, PlainToken: plain}
		} else {
			var token entity.SDWANEnrollmentToken
			if err := tx.WithContext(ctx).
				Where("id = ? AND tenant_id = ?", tokenID, tenantID).
				Take(&token).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return errs.ErrEnrollTokenInvalid
				}
				return errs.ErrDB.WithErr(err)
			}
			if token.Status != "active" {
				return errs.ErrEnrollTokenInvalid
			}
			if token.ExpiresAt != nil && !token.ExpiresAt.After(now) {
				return errs.ErrEnrollTokenInvalid
			}
		}

		if err := tx.Model(&entity.SDWANEnrollment{}).
			Where("id = ? AND tenant_id = ?", enr.ID, tenantID).
			Updates(map[string]any{
				"token_id":    tokenID,
				"claimed_at":  nil,
				"claimed_ip":  "",
				"update_by":   userID,
				"update_time": now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		enr.TokenID = tokenID
		enr.ClaimedAt = nil
		enr.ClaimedIP = ""

		if err := tx.Model(&entity.SDWANNodeToken{}).
			Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "active").
			Updates(map[string]any{
				"status":      "revoked",
				"revoked_at":  now,
				"update_by":   userID,
				"update_time": now,
			}).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}

		result = &SDWANClaimRearmResult{
			Node:            node,
			Enrollment:      &enr,
			EnrollmentToken: issued,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Agent：令牌校验
// ---------------------------------------------------------------------------

// sdwanAgentTokenLazyTouch Agent 令牌最近使用时间的惰性刷新间隔。
const sdwanAgentTokenLazyTouch = time.Minute

// AuthenticateAgentToken 校验 Agent 长期令牌，返回其绑定的租户与节点。
//
// 校验顺序：令牌哈希存在 → 节点状态 → 令牌状态/有效期。
//
// 先判节点是刻意的：节点被阻断/吊销时，Agent 必须停止数据面（Nebula 实例），
// 而不是把它当成“令牌失效”继续转发流量。因此 blocked 返回 ErrNodeBlocked
// （70103），revoked/已软删除返回 ErrEnrollStageInvalid（70106）。只有持有
// 正确令牌的调用方才能看到这一区分，不会扩大令牌枚举面。节点被吊销时会与
// 令牌一起撤销并被软删除，所以这里用 Unscoped 读取软删除行。
//
// 令牌不存在、已撤销、已过期、跨租户或数据不一致仍统一返回
// ErrAgentTokenInvalid（避免枚举）；数据库异常返回 ErrDB，便于监控排障。
// last_used_at 每分钟最多刷新一次，避免每次心跳都产生一次写放大。
func (s *Service) AuthenticateAgentToken(ctx context.Context, plain string) (*principal.AgentInfo, error) {
	plain = strings.TrimSpace(plain)
	if plain == "" || len(plain) > 256 {
		return nil, errs.ErrAgentTokenInvalid
	}

	var token entity.SDWANNodeToken
	if err := s.Repo.DB.WithContext(ctx).
		Where("token_hash = ?", sdwanTokenHash(plain)).
		Take(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrAgentTokenInvalid
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	if token.TenantID == 0 || token.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}

	// Unscoped：吊销节点已软删除，普通查询会误判为“令牌无效”。
	var node entity.SDWANNode
	if err := s.Repo.DB.WithContext(ctx).Unscoped().
		Where("id = ? AND tenant_id = ?", token.NodeID, token.TenantID).
		Take(&node).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrAgentTokenInvalid
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	if node.Status == "blocked" {
		return nil, errs.ErrNodeBlocked
	}
	if node.Status == "revoked" || node.Deleted != 0 {
		return nil, errs.ErrEnrollStageInvalid
	}

	now := time.Now()
	if token.Status != "active" {
		return nil, errs.ErrAgentTokenInvalid
	}
	if token.ExpiresAt != nil && !token.ExpiresAt.After(now) {
		return nil, errs.ErrAgentTokenInvalid
	}

	if token.LastUsedAt == nil || now.Sub(*token.LastUsedAt) > sdwanAgentTokenLazyTouch {
		if err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANNodeToken{}).
			Where("id = ? AND status = ?", token.ID, "active").
			Update("last_used_at", now).Error; err != nil {
			return nil, errs.ErrDB.WithErr(err)
		}
	}

	return &principal.AgentInfo{
		TenantID: token.TenantID,
		NodeID:   token.NodeID,
		TokenID:  token.ID,
	}, nil
}

// ---------------------------------------------------------------------------
// Agent：心跳
// ---------------------------------------------------------------------------

// HeartbeatForAgent 处理 Agent 心跳。
//
// 租户与节点由 NodeAuth 从令牌解析，不接受请求体指定的节点 ID。
// 条件更新排除 blocked/revoked，确保心跳不会“复活”被阻断/吊销的节点。
func (s *Service) HeartbeatForAgent(ctx context.Context, req *SDWANAgentHeartbeatReq, info *principal.AgentInfo) (*SDWANAgentHeartbeatResult, error) {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}
	if req == nil {
		req = &SDWANAgentHeartbeatReq{}
	}
	agentVersion := strings.TrimSpace(req.AgentVersion)
	if len(agentVersion) > 32 {
		return nil, errs.Invalid("Agent 版本长度不能超过 32")
	}
	nebulaVersion := strings.TrimSpace(req.NebulaVersion)
	if len(nebulaVersion) > 32 {
		return nil, errs.Invalid("Nebula 版本长度不能超过 32")
	}
	publicIP := strings.TrimSpace(req.PublicIP)
	if publicIP != "" {
		if _, err := netip.ParseAddr(publicIP); err != nil {
			return nil, errs.Invalid("公网 IP 格式不正确")
		}
	}
	tenantID := info.TenantID
	nodeID := info.NodeID
	now := time.Now()

	var result *SDWANAgentHeartbeatResult
	err := s.Repo.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{
			"last_seen":   now,
			"status":      gorm.Expr("CASE WHEN status IN ('online','offline') THEN 'online' ELSE status END"),
			"update_time": now,
		}
		if deviceID := strings.TrimSpace(req.DeviceID); deviceID != "" {
			updates["device_id"] = deviceID
		}
		// health 是可选字段：未上报时不得覆盖库中已有值。
		if req.Health != nil {
			health := *req.Health
			if health < 0 {
				health = 0
			}
			if health > 100 {
				health = 100
			}
			updates["health"] = health
		}
		if agentVersion != "" {
			updates["agent_version"] = agentVersion
		}
		if nebulaVersion != "" {
			updates["nebula_version"] = nebulaVersion
		}
		if publicIP != "" {
			updates["public_ip"] = publicIP
		}

		res := tx.Model(&entity.SDWANNode{}).
			Where("id = ? AND tenant_id = ? AND status NOT IN ?", nodeID, tenantID, []string{"blocked", "revoked"}).
			Updates(updates)
		if res.Error != nil {
			return errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected == 0 {
			// 可能是节点不存在，也可能是被阻断/吊销：统一按不可用处理。
			var node entity.SDWANNode
			if err := tx.WithContext(ctx).
				Where("id = ? AND tenant_id = ?", nodeID, tenantID).
				Take(&node).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return errs.ErrNodeNotFound
				}
				return errs.ErrDB.WithErr(err)
			}
			if node.Status == "blocked" {
				return errs.ErrNodeBlocked
			}
			return errs.ErrEnrollStageInvalid
		}

		var node entity.SDWANNode
		if err := tx.WithContext(ctx).
			Where("id = ? AND tenant_id = ?", nodeID, tenantID).
			Take(&node).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		if deviceID := strings.TrimSpace(req.DeviceID); deviceID != "" {
			if node.DeviceID != "" && node.DeviceID != deviceID {
				return errs.ErrIdentityMismatch
			}
			node.DeviceID = deviceID
		}

		// 只下发 active 绑定：迁移中的 leaving 节点会在此轮心跳中消失，
		// Agent 据此停止该网络实例（指标 48）。
		var bindings []entity.SDWANNodeNetwork
		if err := tx.WithContext(ctx).
			Where("tenant_id = ? AND node_id = ? AND status = ?", tenantID, nodeID, "active").
			Order("id ASC").Find(&bindings).Error; err != nil {
			return errs.ErrDB.WithErr(err)
		}
		networks := make([]SDWANAgentHeartbeatNetwork, 0, len(bindings))
		for i := range bindings {
			b := bindings[i]
			networks = append(networks, SDWANAgentHeartbeatNetwork{
				NetworkID:     b.NetworkID,
				ConfigVersion: b.ConfigVersion,
				VirtualIP:     b.VirtualIP,
				Role:          b.Role,
			})
		}

		result = &SDWANAgentHeartbeatResult{
			NodeID:        node.ID,
			NodeStatus:    node.Status,
			DeviceID:      node.DeviceID,
			Authorization: s.sdwanAgentAuthorization(ctx, tx, tenantID, node.ID, node.DeviceID),
			Networks:      networks,
			ServerTime:    now,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// RefreshSDWANAgentCredentials 返回节点当前已签发的证书材料（含解密后的私钥）。
//
// 只读取数据库中 status=issued 的记录，绝不会借此签发新证书；节点被阻断或
// 吊销时拒绝，与一次性领取路径保持一致。
func (s *Service) RefreshSDWANAgentCredentials(ctx context.Context, info *principal.AgentInfo) (*SDWANAgentCredentialResult, error) {
	if info == nil || info.TenantID == 0 || info.NodeID == 0 {
		return nil, errs.ErrAgentTokenInvalid
	}
	keyring := s.PKIKeyring
	if keyring == nil {
		return nil, sdwanRuntimeErr("PKI 密钥环")
	}

	node, err := s.loadSDWANNode(ctx, info.TenantID, info.NodeID)
	if err != nil {
		return nil, err
	}
	switch node.Status {
	case "blocked":
		return nil, errs.ErrNodeBlocked
	case "revoked":
		return nil, errs.ErrEnrollStageInvalid
	}

	db := s.Repo.DB.WithContext(ctx)
	credentials, mgmt, err := s.collectSDWANNodeCredentials(ctx, db, pki.New(db, keyring), info.TenantID, node)
	if err != nil {
		return nil, err
	}
	return &SDWANAgentCredentialResult{
		TenantID:    info.TenantID,
		NodeID:      node.ID,
		SN:          node.SN,
		Status:      node.Status,
		Credentials: credentials,
		Mgmt:        mgmt,
		ServerTime:  time.Now(),
	}, nil
}
