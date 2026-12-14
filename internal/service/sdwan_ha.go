package service

// 本文件覆盖 WS4-4a 的控制器高可用领导租约。
//
// sdwan_ha_lease 按区域（region_id）保存唯一一行，行内的 holder/token/expires_at
// 描述该区域当前的主控（leader）控制器实例。设计约束：
//   - 每区域单行：region_id 上有唯一索引，租约记录只就地更新、永不软删除；
//   - 抢占原子化：只有 expires_at <= now 的记录可被接管，条件 UPDATE 的
//     RowsAffected 决定谁赢；首次启动时靠 INSERT + 唯一索引兜底；
//   - 续约带令牌：旧 leader 在租约过期后不能凭旧 token 复活，避免双主；
//   - 释放立即生效：把 expires_at 置为 now，其他实例可马上接管；
//   - 降级运行：拿不到租约的实例 leader=false，控制面转入只读/从属模式，
//     需要主控的写入路径返回 errs.ErrNotLeader。
//
// 租约令牌属于内部凭据，任何对外视图（SDWANHALeaseView）都不包含 token。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/principal"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

const (
	sdwanHALeaseDefaultTTL    = 60 * time.Second
	sdwanHALeaseMinTTL        = 5 * time.Second
	sdwanHALeaseMaxTTL        = 10 * time.Minute
	sdwanHALeaseMaxHolderSize = 128
	sdwanHALeaseAcquireRetry  = 3

	sdwanHALeaseStatusActive   = "active"
	sdwanHALeaseStatusReleased = "released"
	sdwanHALeaseStatusExpired  = "expired"
	sdwanHALeaseStatusNone     = "none"
)

// errSDWANHALeaseNotFound 用于区分「该区域还没有任何租约记录」。
var errSDWANHALeaseNotFound = errors.New("sdwan ha lease not found")

// SDWANHALeaseView 对外租约视图。不含 token，避免内部凭据经接口泄露。
type SDWANHALeaseView struct {
	RegionID   uint64     `json:"regionId,string"`
	RegionCode string     `json:"regionCode"`
	RegionName string     `json:"regionName"`
	Holder     string     `json:"holder"`
	Status     string     `json:"status"` // active|expired|released|none
	Leader     bool       `json:"leader"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	RenewedAt  *time.Time `json:"renewedAt"`
	UpdatedAt  *time.Time `json:"updatedAt"`
}

// SDWANHALeaseQuery 租约列表查询条件。
type SDWANHALeaseQuery struct {
	RegionID uint64 `form:"regionId"`
	Status   string `form:"status"` // 空/all 表示全部
	Page     int    `form:"page"`
	PageSize int    `form:"pageSize"`
}

// AcquireSDWANHALeadership 尝试获取区域的领导租约。
//
// 返回 (lease, true) 表示本实例成为 leader；(lease, false) 表示租约仍由其他
// 实例持有，调用方应进入降级运行而不是当作错误重试。lease 在 false 时返回当前
// 租约快照（可能是 nil，例如首次启动时并发插入失败且记录已被他人接管）。
func (s *Service) AcquireSDWANHALeadership(ctx context.Context, regionID uint64, holder string, ttl time.Duration) (*entity.SDWANHALease, bool, error) {
	if regionID == 0 {
		return nil, false, errs.Invalid("缺少区域 ID")
	}
	holder = strings.TrimSpace(holder)
	if holder == "" || len(holder) > sdwanHALeaseMaxHolderSize {
		return nil, false, errs.Invalid("租约持有者标识不能为空且不超过 128 字符")
	}
	ttl, err := normalizeSDWANHALeaseTTL(ttl)
	if err != nil {
		return nil, false, err
	}

	token := newSDWANHALeaseToken()
	var lastErr error
	for attempt := 0; attempt < sdwanHALeaseAcquireRetry; attempt++ {
		now := time.Now().UTC()
		// 只有已过期（或从未抢占成功）的记录可被接管；条件 UPDATE 是原子抢占点。
		res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANHALease{}).
			Where("region_id = ? AND expires_at <= ?", regionID, now).
			Updates(map[string]any{
				"holder":      holder,
				"token":       token,
				"expires_at":  now.Add(ttl),
				"renewed_at":  now,
				"status":      sdwanHALeaseStatusActive,
				"update_time": now,
			})
		if res.Error != nil {
			return nil, false, errs.ErrDB.WithErr(res.Error)
		}
		if res.RowsAffected > 0 {
			lease, err := s.loadSDWANHALease(ctx, regionID)
			if err != nil {
				return nil, false, err
			}
			return lease, true, nil
		}

		// 没有可接管的行：要么已有未过期 leader（本实例降级），要么记录不存在（首次启动）。
		current, err := s.loadSDWANHALease(ctx, regionID)
		switch {
		case err == nil:
			return current, false, nil
		case !errors.Is(err, errSDWANHALeaseNotFound):
			return nil, false, err
		}

		row := &entity.SDWANHALease{
			BaseLite: entity.BaseLite{ID: id.Next()},
			RegionID: regionID,
			Holder:   holder,
			Token:    token,
			// 与数据库时间同为 UTC，避免容器时区导致租约提前/延后过期。
			ExpiresAt: now.Add(ttl),
			RenewedAt: now,
			Status:    sdwanHALeaseStatusActive,
		}
		if err := s.Repo.DB.WithContext(ctx).Create(row).Error; err != nil {
			lastErr = err
			if isSDWANDuplicateErr(err) {
				// 并发首次抢占：别人先插入了，回到条件 UPDATE 重新判定归属。
				continue
			}
			return nil, false, errs.ErrDB.WithErr(err)
		}
		return row, true, nil
	}
	return nil, false, errs.ErrDB.WithErr(lastErr)
}

// ExtendSDWANHALeadership 续约。
//
// 必须同时匹配 holder 与 token，且记录仍处于 active 且未过期；否则返回
// (nil, false, nil)，表示本实例已失去领导权，调用方应立即降级并重新抢占。
func (s *Service) ExtendSDWANHALeadership(ctx context.Context, regionID uint64, holder, token string, ttl time.Duration) (*entity.SDWANHALease, bool, error) {
	if regionID == 0 {
		return nil, false, errs.Invalid("缺少区域 ID")
	}
	holder = strings.TrimSpace(holder)
	token = strings.TrimSpace(token)
	if holder == "" || token == "" {
		return nil, false, errs.Invalid("续约必须携带持有者标识与租约令牌")
	}
	ttl, err := normalizeSDWANHALeaseTTL(ttl)
	if err != nil {
		return nil, false, err
	}

	now := time.Now().UTC()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANHALease{}).
		Where("region_id = ? AND holder = ? AND token = ? AND status = ? AND expires_at > ?",
			regionID, holder, token, sdwanHALeaseStatusActive, now).
		Updates(map[string]any{
			"expires_at":  now.Add(ttl),
			"renewed_at":  now,
			"update_time": now,
		})
	if res.Error != nil {
		return nil, false, errs.ErrDB.WithErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, false, nil
	}
	lease, err := s.loadSDWANHALease(ctx, regionID)
	if err != nil {
		return nil, false, err
	}
	return lease, true, nil
}

// ReleaseSDWANHALeadership 主动释放租约（幂等）。
//
// 只有持有当前 token 的实例能释放；释放把 expires_at 置为 now，其他实例下一次
// 抢占即可立即接管，无需等待 TTL 自然过期。
func (s *Service) ReleaseSDWANHALeadership(ctx context.Context, regionID uint64, token string) error {
	if regionID == 0 {
		return errs.Invalid("缺少区域 ID")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return errs.Invalid("释放租约必须携带租约令牌")
	}

	now := time.Now().UTC()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANHALease{}).
		Where("region_id = ? AND token = ?", regionID, token).
		Updates(map[string]any{
			"status":      sdwanHALeaseStatusReleased,
			"expires_at":  now,
			"renewed_at":  now,
			"update_time": now,
		})
	if res.Error != nil {
		return errs.ErrDB.WithErr(res.Error)
	}
	return nil
}

// IsSDWANHALeader 判定给定 token 当前是否仍是该区域的有效 leader。
//
// 供写入路径在使用租约前做一次轻量校验；它不是严格 fencing（时钟与网络仍有
// 微小窗口），严格场景应结合配置版本号做二次校验。
func (s *Service) IsSDWANHALeader(ctx context.Context, regionID uint64, token string) (bool, error) {
	token = strings.TrimSpace(token)
	if regionID == 0 || token == "" {
		return false, nil
	}
	var count int64
	err := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANHALease{}).
		Where("region_id = ? AND token = ? AND status = ? AND expires_at > ?",
			regionID, token, sdwanHALeaseStatusActive, time.Now().UTC()).
		Count(&count).Error
	if err != nil {
		return false, errs.ErrDB.WithErr(err)
	}
	return count > 0, nil
}

// GetSDWANHALease 查询单个区域的租约视图。区域不存在或不属于该租户时返回
// ErrRegionNotFound；区域存在但从未有租约时返回 Status="none"。
func (s *Service) GetSDWANHALease(ctx context.Context, regionID uint64, p *principal.Info) (*SDWANHALeaseView, error) {
	region, err := s.loadSDWANRegion(ctx, sdwanTenantID(p), regionID)
	if err != nil {
		return nil, err
	}
	lease, err := s.loadSDWANHALease(ctx, region.ID)
	if err != nil && !errors.Is(err, errSDWANHALeaseNotFound) {
		return nil, err
	}
	if errors.Is(err, errSDWANHALeaseNotFound) {
		lease = nil
	}
	view := buildSDWANHALeaseView(*region, lease, time.Now().UTC())
	return &view, nil
}

// ListSDWANHALeases 按租户列出区域租约视图。
//
// 区域数量级很小（多级控制器通常几十到数百个），因此整表读入后在内存中派生
// 状态并按 status 过滤，再做分页——这样 total 与过滤结果保持一致，而不是
// 「分页后再过滤」造成的数量对不上。
func (s *Service) ListSDWANHALeases(ctx context.Context, q *SDWANHALeaseQuery, p *principal.Info) ([]SDWANHALeaseView, int64, error) {
	page, pageSize := normalizeSDWANPage(q.Page, q.PageSize)
	status, err := normalizeSDWANHALeaseStatusFilter(q.Status)
	if err != nil {
		return nil, 0, err
	}

	var regions []entity.SDWANRegion
	db := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ?", sdwanTenantID(p)).
		Order("id ASC")
	if q.RegionID > 0 {
		db = db.Where("id = ?", q.RegionID)
	}
	if err := db.Find(&regions).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	if len(regions) == 0 {
		return []SDWANHALeaseView{}, 0, nil
	}

	regionIDs := make([]uint64, 0, len(regions))
	for _, r := range regions {
		regionIDs = append(regionIDs, r.ID)
	}
	var leases []entity.SDWANHALease
	if err := s.Repo.DB.WithContext(ctx).
		Where("region_id IN ?", regionIDs).
		Find(&leases).Error; err != nil {
		return nil, 0, errs.ErrDB.WithErr(err)
	}
	leaseByRegion := make(map[uint64]*entity.SDWANHALease, len(leases))
	for i := range leases {
		leaseByRegion[leases[i].RegionID] = &leases[i]
	}

	now := time.Now().UTC()
	views := make([]SDWANHALeaseView, 0, len(regions))
	for _, r := range regions {
		view := buildSDWANHALeaseView(r, leaseByRegion[r.ID], now)
		if status != "" && view.Status != status {
			continue
		}
		views = append(views, view)
	}

	total := int64(len(views))
	start := (page - 1) * pageSize
	if start >= len(views) {
		return []SDWANHALeaseView{}, total, nil
	}
	end := start + pageSize
	if end > len(views) {
		end = len(views)
	}
	return views[start:end], total, nil
}

// ReleaseSDWANHALease 管理端强制释放某区域的领导租约（运维救援用，需
// sdwan:ha:update 权限）。区域不存在或越权返回 ErrRegionNotFound。
func (s *Service) ReleaseSDWANHALease(ctx context.Context, regionID uint64, p *principal.Info) (*SDWANHALeaseView, error) {
	region, err := s.loadSDWANRegion(ctx, sdwanTenantID(p), regionID)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	res := s.Repo.DB.WithContext(ctx).Model(&entity.SDWANHALease{}).
		Where("region_id = ?", region.ID).
		Updates(map[string]any{
			"status":      sdwanHALeaseStatusReleased,
			"expires_at":  now,
			"renewed_at":  now,
			"update_time": now,
		})
	if res.Error != nil {
		return nil, errs.ErrDB.WithErr(res.Error)
	}

	lease, err := s.loadSDWANHALease(ctx, region.ID)
	if err != nil && !errors.Is(err, errSDWANHALeaseNotFound) {
		return nil, err
	}
	if errors.Is(err, errSDWANHALeaseNotFound) {
		lease = nil
	}
	view := buildSDWANHALeaseView(*region, lease, now)
	return &view, nil
}

// ---------------------------------------------------------------------------
// 内部辅助
// ---------------------------------------------------------------------------

// loadSDWANRegion 按租户加载区域；不存在与越权都返回 ErrRegionNotFound。
func (s *Service) loadSDWANRegion(ctx context.Context, tenantID, regionID uint64) (*entity.SDWANRegion, error) {
	if regionID == 0 {
		return nil, errs.ErrRegionNotFound
	}
	var region entity.SDWANRegion
	err := s.Repo.DB.WithContext(ctx).
		Where("tenant_id = ? AND id = ?", tenantID, regionID).
		Take(&region).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errs.ErrRegionNotFound
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return &region, nil
}

func (s *Service) loadSDWANHALease(ctx context.Context, regionID uint64) (*entity.SDWANHALease, error) {
	var lease entity.SDWANHALease
	err := s.Repo.DB.WithContext(ctx).
		Where("region_id = ?", regionID).
		Take(&lease).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errSDWANHALeaseNotFound
		}
		return nil, errs.ErrDB.WithErr(err)
	}
	return &lease, nil
}

func normalizeSDWANHALeaseTTL(ttl time.Duration) (time.Duration, error) {
	if ttl <= 0 {
		return sdwanHALeaseDefaultTTL, nil
	}
	if ttl < sdwanHALeaseMinTTL || ttl > sdwanHALeaseMaxTTL {
		return 0, errs.Invalid("领导租约有效期必须在 5 秒到 10 分钟之间")
	}
	return ttl, nil
}

func normalizeSDWANHALeaseStatusFilter(status string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "all":
		return "", nil
	case sdwanHALeaseStatusActive, sdwanHALeaseStatusExpired, sdwanHALeaseStatusReleased, sdwanHALeaseStatusNone:
		return strings.ToLower(strings.TrimSpace(status)), nil
	default:
		return "", errs.Invalid("租约状态只能是 active、expired、released 或 none")
	}
}

// buildSDWANHALeaseView 派生对外状态：存储值 active 但已过期时展示为 expired，
// 无租约记录展示为 none，避免把「已崩溃但尚未被接管」的主控展示成健康。
func buildSDWANHALeaseView(region entity.SDWANRegion, lease *entity.SDWANHALease, now time.Time) SDWANHALeaseView {
	view := SDWANHALeaseView{
		RegionID:   region.ID,
		RegionCode: region.Code,
		RegionName: region.Name,
		Status:     sdwanHALeaseStatusNone,
	}
	if lease == nil {
		return view
	}
	view.Holder = lease.Holder
	view.RenewedAt = sdwanHALeaseTimePtr(lease.RenewedAt)
	view.UpdatedAt = lease.UpdateTime
	expires := lease.ExpiresAt
	view.ExpiresAt = &expires
	switch lease.Status {
	case sdwanHALeaseStatusActive:
		if lease.ExpiresAt.After(now) {
			view.Status = sdwanHALeaseStatusActive
			view.Leader = true
		} else {
			view.Status = sdwanHALeaseStatusExpired
		}
	case sdwanHALeaseStatusReleased, sdwanHALeaseStatusExpired:
		view.Status = lease.Status
	default:
		// 历史数据或未知状态：没有有效租约即视为 none。
		view.Status = sdwanHALeaseStatusExpired
	}
	return view
}

func sdwanHALeaseTimePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	v := t
	return &v
}

func newSDWANHALeaseToken() string {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf[:])
}
