package pki

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/slackhq/nebula/cert"
	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 本文件是 PKI 层的统一入口，负责：
//   - 每个虚拟网络独立的 Nebula CA（指标 13/41）；
//   - 管理通道 ECDSA / SM2 CA 与终端证书（指标 10/11/12）；
//   - 证书全生命周期：签发、续期、吊销、校验、指纹黑名单（指标 8/9）。

// certResult 是底层签发函数的统一返回值。
type certResult struct {
	Serial      string
	CertPEM     string
	KeyPEM      string
	KeyStore    []byte // 原始密钥材料：Nebula 为 32 字节标量，X.509/SM2 为 PKCS#8 DER
	Fingerprint string
	Networks    []string
}

// Service PKI 业务服务。
type Service struct {
	db      *gorm.DB
	keyring *Keyring
	mu      sync.Mutex // 串行化 CA 创建，避免同一网络并发产生多张 CA
}

// New 创建 PKI 服务。
//
// keyring 用于加密落库的私钥；传 nil 时 EnsureCA/Issue 会在使用时返回错误，
// 方便在尚未配置 PKI 密钥的只读场景下复用证书查询接口。
func New(db *gorm.DB, keyring *Keyring) *Service {
	return &Service{db: db, keyring: keyring}
}

// CARequest 创建/获取 CA 的参数。
type CARequest struct {
	TenantID  uint64
	NetworkID uint64        // >0 表示虚拟网络独立 CA；0 表示管理通道 CA
	Kind      string        // ecdsa|sm2，留空按网络/管理默认
	Name      string        // 证书 Name / CN，留空自动生成
	Subject   string        // 组织等主题信息（逗号分隔）
	Lifetime  time.Duration // 留空默认 10 年
	IsRoot    bool
}

// IssueRequest 签发终端证书的参数。
type IssueRequest struct {
	TenantID     uint64
	NetworkID    uint64 // Nebula 证书必填；管理通道证书忽略（租户级）
	CAID         uint64 // 可选，指定签发 CA；为空按网络/管理默认 CA
	NodeID       uint64 // 可选，绑定节点身份
	Kind         string // nebula|mgmt|sm2，留空按 NetworkID 推断
	CommonName   string
	Organization string
	Networks     []string // Nebula 地址段（CIDR 或裸 IP）
	IPs          []string // 管理通道证书的 IP SAN
	DNSNames     []string // 管理通道证书的 DNS SAN
	Groups       []string // Nebula 证书分组（ABAC/CBAC）
	Permissions  []string // 附加权限标识
	Lifetime     time.Duration
	RenewedFrom  string // 续期来源序列号
	Remark       string
	CreateBy     uint64
}

// IssuedCert 签发结果，私钥只在此处返回一次。
type IssuedCert struct {
	Cert        *entity.SDWANCert
	CertPEM     string
	KeyPEM      string
	CAPEM       string
	Fingerprint string
}

// EnsureCA 获取（不存在则创建）指定网络/管理通道的 CA。
//
// 同一 tenant + network + kind 只保留一张 active CA；
// 已存在时直接返回，保证重复调用幂等。
func (s *Service) EnsureCA(ctx context.Context, req CARequest) (*entity.SDWANCA, error) {
	if s == nil || s.db == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	kind, err := normalizeCAKind(req.Kind, req.NetworkID)
	if err != nil {
		return nil, err
	}
	if req.NetworkID > 0 && kind != CAKindECDSA {
		return nil, errs.Invalid("虚拟网络数据面 CA 必须使用 ECDSA P-256")
	}
	name := defaultCAName(req.NetworkID, kind, req.Name)
	if len(name) > maxNameLength {
		return nil, errs.Invalid(fmt.Sprintf("CA 名称长度不能超过 %d", maxNameLength))
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, err := s.findActiveCA(ctx, req.TenantID, req.NetworkID, kind)
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	if existing != nil {
		return existing, nil
	}

	if s.keyring == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 密钥环未初始化"))
	}

	now := time.Now().UTC()
	lifetime := req.Lifetime
	if lifetime <= 0 {
		lifetime = DefaultCALifetime
	}
	notBefore := now.Add(-clockSkew)
	notAfter := now.Add(lifetime)
	serial, err := randomSerial()
	if err != nil {
		return nil, errs.ErrCertIssueFailed.WithErr(err)
	}

	activeKey := fmt.Sprintf("%d:%d:%s", req.TenantID, req.NetworkID, kind)
	rec := &entity.SDWANCA{
		Base: entity.Base{
			ID:         id.Next(),
			CreateTime: now,
			UpdateTime: &now,
			Remark:     "自动创建",
		},
		TenantID:  req.TenantID,
		NetworkID: req.NetworkID,
		Name:      name,
		Kind:      kind,
		Subject:   strings.TrimSpace(req.Subject),
		Serial:    serial,
		NotBefore: &notBefore,
		NotAfter:  &notAfter,
		Status:    "active",
		IsRoot:    true,
		ActiveKey: &activeKey,
	}

	var certPEM string
	var keyStore []byte
	switch {
	case req.NetworkID > 0:
		privRaw, pubRaw, err := generateP256Key()
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
		certPEM, err = createNebulaCA(rec, privRaw, pubRaw)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
		keyStore = privRaw
	case kind == CAKindSM2:
		priv, err := generateSM2Key()
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
		certPEM, err = createSM2CA(rec, priv)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
		keyStore, _, err = encodeSM2PrivateKey(priv)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
	default:
		priv, err := generateECDSAKey()
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
		certPEM, err = createX509CA(rec, priv)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
		keyStore, _, err = encodeECDSAPrivateKey(priv)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
	}

	enc, err := s.keyring.Seal(keyStore)
	if err != nil {
		return nil, errs.ErrCertIssueFailed.WithErr(err)
	}
	rec.CertPEM = certPEM
	rec.KeyEnc = enc

	if err := s.db.WithContext(ctx).Create(rec).Error; err != nil {
		// 唯一索引 uk_sdwan_ca_active_key 冲突：其它实例已抢先创建同一 active CA，
		// 回读该行返回，保持 EnsureCA 跨实例幂等。
		if existing, findErr := s.findActiveCA(ctx, req.TenantID, req.NetworkID, kind); findErr == nil && existing != nil {
			return existing, nil
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return rec, nil
}

// Issue 签发终端证书并持久化全生命周期记录。
func (s *Service) Issue(ctx context.Context, req IssueRequest) (*IssuedCert, error) {
	return s.issue(ctx, s.db, req)
}

// issue 在给定 db/tx 上完成签发，便于 Renew 把“旧证书作废 + 新证书签发”放进同一事务。
func (s *Service) issue(ctx context.Context, db *gorm.DB, req IssueRequest) (*IssuedCert, error) {
	if s == nil || s.db == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	if s.keyring == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 密钥环未初始化"))
	}

	kind, err := resolveKind(req)
	if err != nil {
		return nil, err
	}
	if kind == KindNebula && req.NetworkID == 0 {
		return nil, errs.Invalid("Nebula 证书必须指定虚拟网络")
	}
	cn := strings.TrimSpace(req.CommonName)
	if cn == "" {
		return nil, errs.Invalid("证书 CommonName 不能为空")
	}
	if len(cn) > maxNameLength {
		return nil, errs.Invalid(fmt.Sprintf("证书名称长度不能超过 %d", maxNameLength))
	}

	ca, caKey, err := s.loadCA(ctx, db, req.TenantID, kind, req)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	lifetime := req.Lifetime
	if lifetime <= 0 {
		lifetime = DefaultLeafLifetime
	}
	notBefore := now.Add(-clockSkew)
	notAfter := now.Add(lifetime)
	caNotAfter := derefTime(ca.NotAfter)
	if caNotAfter.IsZero() || !caNotAfter.After(notBefore) {
		return nil, errs.ErrCertExpired.WithErr(fmt.Errorf("CA %s 已过期，无法签发", ca.Name))
	}
	if notAfter.After(caNotAfter) {
		// 终端证书有效期不得超过 CA，避免 CA 轮换后出现悬空证书。
		notAfter = caNotAfter
	}

	serial, err := randomSerial()
	if err != nil {
		return nil, errs.ErrCertIssueFailed.WithErr(err)
	}

	var res *certResult
	switch kind {
	case KindNebula:
		// 数据面证书保留 CIDR 写入时的主机地址（10.88.0.2/16 不归一为
		// 10.88.0.0/16）：Nebula 会按 Addr() 建 myVpnAddrsTable，各节点若
		// 写入同一网络地址会互相判定“与自己握手”而无法建链。
		prefixes, err := hostPrefixesKeepHost(req.Networks, req.IPs, true)
		if err != nil {
			return nil, errs.InvalidErr(err)
		}
		if len(prefixes) == 0 {
			return nil, errs.Invalid("数据面证书至少需要一个地址段")
		}
		res, err = issueNebulaLeaf(ca, caKey, cn, serial, prefixes, normalizeGroups(req.Groups), notBefore, notAfter)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
	case KindMgmt:
		res, err = issueX509Leaf(ca, caKey, cn, serial, req.Organization, req.IPs, req.DNSNames, notBefore, notAfter)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
	case KindSM2:
		res, err = issueSM2Leaf(ca, caKey, cn, serial, req.Organization, req.IPs, req.DNSNames, notBefore, notAfter)
		if err != nil {
			return nil, errs.ErrCertIssueFailed.WithErr(err)
		}
	default:
		return nil, errs.Invalid("未知证书类型: " + kind)
	}

	keyEnc, err := s.keyring.Seal(res.KeyStore)
	if err != nil {
		return nil, errs.ErrCertIssueFailed.WithErr(err)
	}

	networkID := req.NetworkID
	if kind != KindNebula {
		// 管理通道证书是租户级身份，不归属具体虚拟网络（指标 12/39）。
		networkID = 0
	}
	networks := res.Networks
	if kind != KindNebula {
		networks = cleanAddrs(req.IPs)
	}

	rec := &entity.SDWANCert{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   req.CreateBy,
			CreateTime: now,
			UpdateBy:   req.CreateBy,
			UpdateTime: &now,
			Remark:     req.Remark,
		},
		TenantID:    req.TenantID,
		NetworkID:   networkID,
		CAID:        ca.ID,
		NodeID:      req.NodeID,
		Serial:      res.Serial,
		Subject:     cn,
		Kind:        kind,
		Fingerprint: res.Fingerprint,
		CertPEM:     res.CertPEM,
		KeyEnc:      keyEnc,
		Org:         strings.TrimSpace(req.Organization),
		Networks:    strings.Join(networks, ","),
		Groups:      strings.Join(normalizeGroups(req.Groups), ","),
		Permissions: strings.Join(normalizeGroups(req.Permissions), ","),
		NotBefore:   &notBefore,
		NotAfter:    &notAfter,
		Status:      "issued",
		RenewedFrom: strings.TrimSpace(req.RenewedFrom),
	}

	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(rec).Error; err != nil {
			return err
		}
		return s.upsertNodeIdentity(ctx, tx, rec)
	})
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	return &IssuedCert{
		Cert:        rec,
		CertPEM:     res.CertPEM,
		KeyPEM:      res.KeyPEM,
		CAPEM:       ca.CertPEM,
		Fingerprint: res.Fingerprint,
	}, nil
}

// Reissue 在调用方事务内重签证书：旧记录标记为 renewed，新证书按 req 指定的
// 网段/分组签发。用于证书网段协商（例如旧版本只含虚拟 IP /32 的数据面证书）。
//
// 不做条件更新：调用方已持有事务与旧证书快照，SQLite 单写连接保证串行。
func (s *Service) Reissue(ctx context.Context, tx *gorm.DB, tenantID uint64, oldSerial string, req IssueRequest) (*IssuedCert, error) {
	if s == nil || s.keyring == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 密钥环未初始化"))
	}
	var old entity.SDWANCert
	err := tx.WithContext(ctx).
		Where("tenant_id = ? AND serial = ?", tenantID, oldSerial).
		Take(&old).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrCertNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	now := time.Now().UTC()
	if err := tx.WithContext(ctx).Model(&entity.SDWANCert{}).
		Where("id = ?", old.ID).
		Updates(map[string]any{"status": "renewed", "update_time": &now}).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	req.TenantID = tenantID
	return s.issue(ctx, tx, req)
}

// Renew 为指定证书续期：使用新密钥对重新签发，并将旧记录标记为 renewed。
func (s *Service) Renew(ctx context.Context, tenantID uint64, serial string, lifetime time.Duration) (*IssuedCert, error) {
	if s == nil || s.db == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return nil, errs.Invalid("证书序列号不能为空")
	}

	var old entity.SDWANCert
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND serial = ?", tenantID, serial).
		Take(&old).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrCertNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	switch old.Status {
	case "revoked":
		return nil, errs.ErrCertRevoked
	case "renewed":
		return nil, errs.Invalid("证书已续期，请使用新证书")
	}

	req := IssueRequest{
		TenantID:     tenantID,
		NetworkID:    old.NetworkID,
		CAID:         old.CAID,
		NodeID:       old.NodeID,
		Kind:         old.Kind,
		CommonName:   old.Subject,
		Organization: old.Org,
		Networks:     splitList(old.Networks),
		Groups:       splitList(old.Groups),
		Permissions:  splitList(old.Permissions),
		Lifetime:     lifetime,
		RenewedFrom:  old.Serial,
		Remark:       old.Remark,
		CreateBy:     old.UpdateBy,
	}
	if old.Kind != KindNebula {
		// 管理通道证书的 Networks 字段存的是 IP SAN。
		req.Networks = nil
		req.IPs = splitList(old.Networks)
	}

	// 旧证书作废与新证书签发必须原子完成：条件更新只在旧记录仍为 issued 时生效，
	// 并发续期/吊销时 RowsAffected 为 0，直接返回 70204 并回滚。
	var issued *IssuedCert
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		res := tx.Model(&entity.SDWANCert{}).
			Where("id = ? AND status = ?", old.ID, "issued").
			Updates(map[string]any{"status": "renewed", "update_time": &now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errs.ErrCertRevoked
		}
		newIssued, err := s.issue(ctx, tx, req)
		if err != nil {
			return err
		}
		issued = newIssued
		return nil
	})
	if err != nil {
		var ae *errs.AppError
		if errors.As(err, &ae) {
			return nil, err
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return issued, nil
}

// Revoke 吊销证书：更新状态并同步节点身份凭证。
func (s *Service) Revoke(ctx context.Context, tenantID uint64, serial, reason string) error {
	if s == nil || s.db == nil {
		return errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return errs.Invalid("证书序列号不能为空")
	}

	var rec entity.SDWANCert
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND serial = ?", tenantID, serial).
		Take(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errs.ErrCertNotFound
	}
	if err != nil {
		return errs.ErrDB.WithErr(err)
	}
	if rec.Status == "revoked" {
		return nil
	}

	now := time.Now().UTC()
	reason = strings.TrimSpace(reason)
	if len(reason) > 255 {
		reason = reason[:255]
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&entity.SDWANCert{}).
			Where("id = ?", rec.ID).
			Updates(map[string]any{
				"status":        "revoked",
				"revoke_reason": reason,
				"revoked_at":    &now,
				"update_time":   &now,
			}).Error; err != nil {
			return err
		}
		if rec.Kind == KindNebula {
			return nil
		}
		return tx.Model(&entity.SDWANNodeIdentity{}).
			Where("tenant_id = ? AND serial = ?", tenantID, rec.Serial).
			Updates(map[string]any{"status": "revoked", "update_time": &now}).Error
	})
	if err != nil {
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// Verify 校验证书状态与有效期，供入网/管理通道 mTLS 使用。
func (s *Service) Verify(ctx context.Context, tenantID uint64, serial string) (*entity.SDWANCert, error) {
	if s == nil || s.db == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return nil, errs.Invalid("证书序列号不能为空")
	}

	var rec entity.SDWANCert
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND serial = ?", tenantID, serial).
		Take(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errs.ErrCertNotFound
	}
	if err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	switch rec.Status {
	case "revoked", "renewed":
		// 已吊销与被续期替代的证书都不再可用于校验。
		return nil, errs.ErrCertRevoked
	case "expired":
		return nil, errs.ErrCertExpired
	}

	now := time.Now().UTC()
	if nb := derefTime(rec.NotBefore); !nb.IsZero() && now.Before(nb) {
		return nil, errs.ErrCertVerifyFailed.WithErr(fmt.Errorf("证书尚未生效: %s", rec.Serial))
	}
	if na := derefTime(rec.NotAfter); !na.IsZero() && now.After(na) {
		// 惰性维护状态，避免额外的定时扫描任务。
		_ = s.db.WithContext(ctx).
			Model(&entity.SDWANCert{}).
			Where("id = ? AND status = ?", rec.ID, "issued").
			Update("status", "expired").Error
		return nil, errs.ErrCertExpired
	}
	return &rec, nil
}

// VerifyNodeCert 在 Verify 基础上校验证书与节点身份、地址归属是否一致。
//
// 指标 9：拒绝证书合法但身份不匹配的中继/接入请求。
func (s *Service) VerifyNodeCert(ctx context.Context, tenantID uint64, serial string, nodeID uint64, addrs []string) (*entity.SDWANCert, error) {
	rec, err := s.Verify(ctx, tenantID, serial)
	if err != nil {
		return nil, err
	}
	if rec.NodeID == 0 || rec.NodeID != nodeID {
		return nil, errs.ErrIdentityMismatch
	}
	if len(addrs) > 0 {
		if err := certCoversNetworks(splitList(rec.Networks), addrs); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

// Blocklist 返回指定虚拟网络下已吊销的 Nebula 证书指纹（指标 8/9）。
func (s *Service) Blocklist(ctx context.Context, networkID uint64) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	var fingerprints []string
	if err := s.db.WithContext(ctx).
		Model(&entity.SDWANCert{}).
		Where("network_id = ? AND kind = ? AND status = ?", networkID, KindNebula, "revoked").
		Order("id ASC").
		Pluck("fingerprint", &fingerprints).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	seen := make(map[string]struct{}, len(fingerprints))
	out := make([]string, 0, len(fingerprints))
	for _, fp := range fingerprints {
		fp = strings.TrimSpace(fp)
		if fp == "" {
			continue
		}
		if _, ok := seen[fp]; ok {
			continue
		}
		seen[fp] = struct{}{}
		out = append(out, fp)
	}
	sort.Strings(out)
	return out, nil
}

// CAPEM 返回指定租户虚拟网络的 CA 证书（Nebula lighthouse / 节点配置使用）。
func (s *Service) CAPEM(ctx context.Context, tenantID, networkID uint64) (string, error) {
	if s == nil || s.db == nil {
		return "", errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	var ca entity.SDWANCA
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND kind = ? AND status = ?", tenantID, networkID, CAKindECDSA, "active").
		Order("id DESC").
		Take(&ca).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", errs.ErrCANotFound
	}
	if err != nil {
		return "", errs.ErrDB.WithErr(err)
	}
	return ca.CertPEM, nil
}

// PrivateKeyPEM 解密并返回证书私钥（仅签发给节点时使用，已吊销/已续期证书拒绝）。
func (s *Service) PrivateKeyPEM(ctx context.Context, tenantID uint64, serial string) (string, error) {
	if s == nil || s.db == nil {
		return "", errs.ErrInternal.WithErr(fmt.Errorf("PKI 服务未初始化"))
	}
	if s.keyring == nil {
		return "", errs.ErrInternal.WithErr(fmt.Errorf("PKI 密钥环未初始化"))
	}
	var rec entity.SDWANCert
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND serial = ?", tenantID, serial).
		Take(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", errs.ErrCertNotFound
	}
	if err != nil {
		return "", errs.ErrDB.WithErr(err)
	}
	if rec.Status == "revoked" || rec.Status == "renewed" {
		return "", errs.ErrCertRevoked
	}
	raw, err := s.keyring.Open(rec.KeyEnc)
	if err != nil {
		return "", errs.ErrCertVerifyFailed.WithErr(err)
	}
	switch rec.Kind {
	case KindNebula:
		return string(cert.MarshalPrivateKeyToPEM(cert.Curve_P256, raw)), nil
	case KindMgmt, KindSM2:
		block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
		if block == nil {
			return "", errs.ErrCertVerifyFailed.WithErr(fmt.Errorf("私钥 PEM 编码失败"))
		}
		return string(block), nil
	default:
		return "", errs.ErrCertVerifyFailed.WithErr(fmt.Errorf("未知证书类型: %s", rec.Kind))
	}
}

// upsertNodeIdentity 维护节点身份凭证（指标 11：管理通道身份与证书绑定）。
//
// 每个 node + kind 只保留一条有效身份；续期时覆盖为最新证书。
func (s *Service) upsertNodeIdentity(ctx context.Context, tx *gorm.DB, rec *entity.SDWANCert) error {
	if rec.NodeID == 0 || (rec.Kind != KindMgmt && rec.Kind != KindSM2) {
		return nil
	}
	kind := CAKindECDSA
	if rec.Kind == KindSM2 {
		kind = CAKindSM2
	}
	now := time.Now().UTC()
	var identity entity.SDWANNodeIdentity
	err := tx.WithContext(ctx).
		Where("tenant_id = ? AND node_id = ? AND kind = ?", rec.TenantID, rec.NodeID, kind).
		Order("id DESC").
		Take(&identity).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		identity = entity.SDWANNodeIdentity{
			Base: entity.Base{
				ID:         id.Next(),
				CreateBy:   rec.CreateBy,
				CreateTime: now,
				UpdateBy:   rec.UpdateBy,
				UpdateTime: &now,
			},
			TenantID:    rec.TenantID,
			NodeID:      rec.NodeID,
			Kind:        kind,
			Subject:     rec.Subject,
			Serial:      rec.Serial,
			Fingerprint: rec.Fingerprint,
			CertPEM:     rec.CertPEM,
			Status:      "active",
			NotAfter:    rec.NotAfter,
		}
		return tx.Create(&identity).Error
	case err != nil:
		return err
	default:
		return tx.Model(&entity.SDWANNodeIdentity{}).
			Where("id = ?", identity.ID).
			Updates(map[string]any{
				"subject":     rec.Subject,
				"serial":      rec.Serial,
				"fingerprint": rec.Fingerprint,
				"cert_pem":    rec.CertPEM,
				"status":      "active",
				"not_after":   rec.NotAfter,
				"update_by":   rec.UpdateBy,
				"update_time": &now,
			}).Error
	}
}

// loadCA 按证书类型定位签发 CA 并解密 CA 私钥。
func (s *Service) loadCA(ctx context.Context, db *gorm.DB, tenantID uint64, kind string, req IssueRequest) (*entity.SDWANCA, []byte, error) {
	if s.keyring == nil {
		return nil, nil, errs.ErrInternal.WithErr(fmt.Errorf("PKI 密钥环未初始化"))
	}
	networkID := req.NetworkID
	if kind != KindNebula {
		networkID = 0
	}
	caKind := CAKindECDSA
	if kind == KindSM2 {
		caKind = CAKindSM2
	}

	tx := db.WithContext(ctx).
		Where("status = ? AND kind = ?", "active", caKind)
	if req.CAID != 0 {
		tx = tx.Where("id = ?", req.CAID)
	} else {
		tx = tx.Where("tenant_id = ? AND network_id = ?", tenantID, networkID)
	}

	var ca entity.SDWANCA
	err := tx.Order("id DESC").Take(&ca).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, errs.ErrCANotFound
	}
	if err != nil {
		return nil, nil, errs.ErrDB.WithErr(err)
	}
	if ca.TenantID != tenantID {
		return nil, nil, errs.ErrCANotFound
	}
	if kind == KindNebula && ca.NetworkID != networkID {
		return nil, nil, errs.ErrCANotFound
	}
	if ca.KeyEnc == "" {
		return nil, nil, errs.ErrCertIssueFailed.WithErr(fmt.Errorf("CA %s 缺少私钥", ca.Name))
	}

	key, err := s.keyring.Open(ca.KeyEnc)
	if err != nil {
		return nil, nil, errs.ErrCertIssueFailed.WithErr(err)
	}
	return &ca, key, nil
}

// findActiveCA 查询 active CA，不存在返回 (nil, nil)。
func (s *Service) findActiveCA(ctx context.Context, tenantID, networkID uint64, kind string) (*entity.SDWANCA, error) {
	var ca entity.SDWANCA
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND network_id = ? AND kind = ? AND status = ?", tenantID, networkID, kind, "active").
		Order("id DESC").
		Take(&ca).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ca, nil
}

// resolveKind 解析证书类型：留空时按是否绑定虚拟网络推断。
func resolveKind(req IssueRequest) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "":
		if req.NetworkID > 0 {
			return KindNebula, nil
		}
		return KindMgmt, nil
	case KindNebula, KindMgmt, KindSM2:
		return kind, nil
	default:
		return "", errs.Invalid("未知证书类型: " + req.Kind)
	}
}

// normalizeCAKind 解析 CA 类型，留空默认 ECDSA。
func normalizeCAKind(kind string, networkID uint64) (string, error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "":
		return CAKindECDSA, nil
	case CAKindECDSA, CAKindSM2:
		return k, nil
	default:
		return "", errs.Invalid("未知 CA 类型: " + kind)
	}
}

// certCoversNetworks 校验 addrs 是否全部落在证书声明的地址空间内（指标 9）。
func certCoversNetworks(certNetworks, addrs []string) error {
	allowed, err := hostPrefixes(certNetworks, nil)
	if err != nil {
		return errs.ErrCertVerifyFailed.WithErr(err)
	}
	for _, raw := range addrs {
		p, err := parsePrefixOrAddr(raw)
		if err != nil {
			return errs.InvalidErr(err)
		}
		covered := false
		for _, allowedPrefix := range allowed {
			if allowedPrefix.Bits() <= p.Bits() && allowedPrefix.Contains(p.Addr()) {
				covered = true
				break
			}
		}
		if !covered {
			return errs.ErrCertMismatch.WithErr(fmt.Errorf("地址 %s 不在证书授权范围内", raw))
		}
	}
	return nil
}

// parsePrefixOrAddr 把 CIDR 或裸地址解析为前缀（裸地址按主机前缀）。
func parsePrefixOrAddr(raw string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Prefix{}, fmt.Errorf("地址不能为空")
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("非法地址段 %q: %w", s, err)
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("非法地址 %q: %w", s, err)
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// cleanAddrs 去空白并保持顺序。
func cleanAddrs(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// defaultCAName 生成 CA 名称。
func defaultCAName(networkID uint64, kind, name string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	if networkID > 0 {
		return fmt.Sprintf("sdwan-net-%d-ca", networkID)
	}
	if kind == CAKindSM2 {
		return "sdwan-mgmt-sm2-ca"
	}
	return "sdwan-mgmt-ecdsa-ca"
}
