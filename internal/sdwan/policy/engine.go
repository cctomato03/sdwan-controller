package policy

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// Observer 观察每一次访问决策，供审计、指标与故障排查使用（指标 37）。
//
// Observe 必须快速返回：它运行在数据面决策路径上，阻塞会直接放大单包延迟
// （指标 23）。传入的 Request 是决策时的副本，可以安全读取但不应修改。
type Observer interface {
	Observe(req *Request, decision Decision)
}

// ObserverFunc 让普通函数实现 Observer。
type ObserverFunc func(req *Request, decision Decision)

func (f ObserverFunc) Observe(req *Request, decision Decision) {
	if f != nil {
		f(req, decision)
	}
}

// Option 配置引擎。
type Option func(*Engine)

// WithClock 注入时钟，便于测试、回放与时间窗校验。
func WithClock(clock func() time.Time) Option {
	return func(e *Engine) {
		if clock != nil {
			e.clock = clock
		}
	}
}

// WithObserver 注册决策观察者。
func WithObserver(observer Observer) Option {
	return func(e *Engine) {
		if observer != nil {
			e.observer = observer
		}
	}
}

// Engine 是策略引擎入口。
//
// 并发模型：Decide 只读取 atomic 快照，无锁、无分配（命中路径上的切片均为编译期
// 产物）；Reload/Start 通过 reloadMu 串行化编译，避免并发写入共享状态。
type Engine struct {
	db       *gorm.DB
	clock    func() time.Time
	observer Observer

	snap     atomic.Pointer[snapshot]
	reloadMu sync.Mutex
	lastErr  error
}

// New 创建策略引擎。db 为 nil 时只能用于纯内存决策（测试/回放）。
func New(db *gorm.DB, opts ...Option) *Engine {
	e := &Engine{db: db, clock: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e
}

// Reload 强制重新编译并发布快照。控制面写入策略/授权后应立即调用，
// 保证变更在 5 秒内生效（指标 26）。
func (e *Engine) Reload(ctx context.Context) error {
	_, err := e.refresh(ctx, true)
	return err
}

// Start 先加载一次快照，然后按 interval 周期检查变更（默认 2s）。
// ctx 取消后停止后台刷新。
func (e *Engine) Start(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		interval = DefaultRefreshInterval
	}
	if err := e.Reload(ctx); err != nil {
		return err
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = e.refresh(ctx, false)
			}
		}
	}()
	return nil
}

// refresh 按需重编译。force 为 true 时忽略指纹直接编译。
//
// 指纹与编译全程持有 reloadMu：Decide 只读取 atomic 快照，不受该锁影响，
// 因此串行化刷新不会放大数据面延迟。
func (e *Engine) refresh(ctx context.Context, force bool) (bool, error) {
	if e.db == nil {
		return false, fmt.Errorf("策略引擎未绑定数据库")
	}

	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()

	fingerprint, err := e.fingerprint(ctx)
	if err != nil {
		e.lastErr = err
		return false, err
	}
	if current := e.snap.Load(); !force && current != nil && current.fingerprint == fingerprint {
		e.lastErr = nil
		return false, nil
	}
	next, err := e.load(ctx, fingerprint)
	if err != nil {
		e.lastErr = err
		return false, err
	}
	e.snap.Store(next)
	e.lastErr = nil
	return true, nil
}

// LastError 返回最近一次刷新失败的原因（成功后清空）。
func (e *Engine) LastError() error {
	e.reloadMu.Lock()
	defer e.reloadMu.Unlock()
	return e.lastErr
}

// fingerprint 计算策略相关表的轻量指纹。只在指纹变化时重编译，
// 避免每 2 秒做一次全量查询与编译。
func (e *Engine) fingerprint(ctx context.Context) (string, error) {
	tables := []struct {
		name  string
		model any
	}{
		{"policy", &entity.SDWANPolicy{}},
		{"domain", &entity.SDWANSecurityDomain{}},
		{"network", &entity.SDWANNetwork{}},
		{"grant", &entity.SDWANTempGrant{}},
		{"escape", &entity.SDWANEscapeGrant{}},
	}
	var b strings.Builder
	for _, t := range tables {
		var count int64
		var maxID uint64
		var updated any
		row := e.db.WithContext(ctx).Model(t.model).
			Select("COUNT(*), COALESCE(MAX(id), 0), MAX(update_time)").Row()
		if err := row.Scan(&count, &maxID, &updated); err != nil {
			return "", errs.ErrDB.WithErr(fmt.Errorf("读取 %s 指纹: %w", t.name, err))
		}
		fmt.Fprintf(&b, "%s:%d:%d:%v;", t.name, count, maxID, updated)
	}
	return b.String(), nil
}

// load 读取全量策略数据并编译快照。任何编译失败都只会让对应租户 fail-closed，
// 不会让整个快照加载失败（指标 37：错误策略不得被静默放行）。
func (e *Engine) load(ctx context.Context, fingerprint string) (*snapshot, error) {
	db := e.db.WithContext(ctx)
	now := e.clock()

	var policies []entity.SDWANPolicy
	if err := db.Where("enabled = ?", true).Find(&policies).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	var domains []entity.SDWANSecurityDomain
	if err := db.Find(&domains).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	var networks []entity.SDWANNetwork
	if err := db.Find(&networks).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	var grants []entity.SDWANTempGrant
	if err := db.Where("status IN ?", []string{"active", ""}).Find(&grants).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}
	var escapes []entity.SDWANEscapeGrant
	if err := db.Where("status IN ?", []string{"active", ""}).Find(&escapes).Error; err != nil {
		return nil, errs.ErrDB.WithErr(err)
	}

	s := buildSnapshot(now, policies, domains, networks, grants, escapes)
	s.fingerprint = fingerprint
	if current := e.snap.Load(); current != nil {
		s.version = current.version + 1
	} else {
		s.version = 1
	}
	return s, nil
}

// Decide 执行一次访问决策。热路径无锁、无反射；单次决策的复杂度与命中位置相关。
func (e *Engine) Decide(req Request) Decision {
	snap := e.snap.Load()
	if snap == nil {
		return e.record(&req, deny("策略引擎尚未加载"))
	}
	decision := e.decide(snap, &req)
	return e.record(&req, decision)
}

func (e *Engine) record(req *Request, decision Decision) Decision {
	if e.observer != nil {
		e.observer.Observe(req, decision)
	}
	return decision
}

func (e *Engine) decide(snap *snapshot, req *Request) Decision {
	// 决策时间只能来自引擎注入的时钟，请求主体不得覆盖：
	// 否则调用方可用任意时间绕过授权有效期与时间窗（指标 24/31）。
	now := e.clock()
	if req.TenantID == 0 && req.Subject != nil {
		req.TenantID = req.Subject.TenantID
	}
	// 跨租户请求在进入规则匹配前即拒绝，并标记以便审计（指标 37）。
	if req.Subject != nil && req.Subject.TenantID != 0 && req.Subject.TenantID != req.TenantID {
		d := deny("跨租户访问被拒绝")
		d.CrossTenant = true
		return d
	}
	req.Protocol = normalizeProto(req.Protocol)

	tenant := snap.tenants[req.TenantID]
	if tenant == nil {
		return deny("租户无可用策略")
	}
	if len(tenant.broken) > 0 {
		return deny("策略编译失败，租户按 fail-closed 拒绝")
	}

	var network *networkState
	if req.NetworkID != 0 {
		network = tenant.networks[req.NetworkID]
		if network == nil {
			return deny("虚拟网络不存在")
		}
	}

	// 1. 逃生授权优先于一切规则（指标 47）。逃生授权是节点级绕过，
	//    即使目标网络被禁用也应放行，便于主控失效时维持基本连通；
	//    但未知网络属于请求错误，不能被授权“创建”出来。
	for _, g := range tenant.escapes {
		if g.match(req, now) {
			return Decision{
				Allow:    true,
				Action:   ActionAllow,
				GrantID:  g.id,
				RuleName: g.name,
				Reason:   "命中逃生授权",
			}
		}
	}
	// 逃生授权之后才拦禁用网络：授权可以绕过，普通流量必须拒绝。
	if network != nil && network.disabled {
		return deny("虚拟网络已禁用")
	}
	// 2. 临时授权带有效期，过期即失效（指标 24/31）。
	for _, g := range tenant.grants {
		if g.match(req, now) {
			return Decision{
				Allow:    true,
				Action:   ActionAllow,
				GrantID:  g.id,
				RuleName: g.name,
				Reason:   "命中临时授权",
			}
		}
	}
	// 3. 普通策略按优先级升序；同优先级内 deny/reject 优先（deny-wins）。
	for i := 0; i < len(tenant.rules); {
		j := i + 1
		for j < len(tenant.rules) && tenant.rules[j].priority == tenant.rules[i].priority {
			j++
		}
		winner := matchPriorityGroup(tenant.rules[i:j], req, now)
		if winner != nil {
			return decisionOfRule(winner)
		}
		i = j
	}
	// 4. 默认动作逐级回退：安全域 → 网络 → 同网络默认放行。
	if req.DstDomainID != 0 {
		domain := tenant.domains[req.DstDomainID]
		if domain == nil {
			return deny("目的安全域不存在")
		}
		if d, ok := decisionOfDomain(domain); ok {
			return d
		}
	} else if req.SrcDomainID != 0 {
		domain := tenant.domains[req.SrcDomainID]
		if domain == nil {
			return deny("源安全域不存在")
		}
		if d, ok := decisionOfDomain(domain); ok {
			return d
		}
	}
	if network != nil {
		switch normalizeAction(network.action) {
		case DefaultAllow:
			return allow("虚拟网络默认放行")
		case DefaultDeny:
			return deny("虚拟网络默认拒绝")
		}
	}
	return allow("同网络默认放行")
}

// matchPriorityGroup 在相同优先级内挑选胜出规则：deny/reject 优先于 allow/relay。
func matchPriorityGroup(rules []*compiledPolicy, req *Request, now time.Time) *compiledPolicy {
	var winner *compiledPolicy
	for _, rule := range rules {
		if !rule.match(req, now) {
			continue
		}
		if winner == nil || !allowish(rule.action) {
			winner = rule
		}
	}
	return winner
}

func allowish(action string) bool {
	return action == ActionAllow || action == ActionRelay
}

func decisionOfRule(rule *compiledPolicy) Decision {
	reason := "命中策略: " + rule.name
	switch rule.action {
	case ActionAllow:
		return Decision{Allow: true, Action: ActionAllow, PolicyID: rule.id, RuleName: rule.name, Reason: reason}
	case ActionRelay:
		return Decision{Allow: true, Action: ActionRelay, PolicyID: rule.id, RuleName: rule.name, Reason: reason}
	case ActionReject:
		return Decision{Allow: false, Action: ActionReject, PolicyID: rule.id, RuleName: rule.name, Reason: reason}
	default:
		return Decision{Allow: false, Action: ActionDeny, PolicyID: rule.id, RuleName: rule.name, Reason: reason}
	}
}

func decisionOfDomain(domain *domainState) (Decision, bool) {
	if domain.zeroTrust {
		return deny("零信任安全域默认拒绝"), true
	}
	switch normalizeAction(domain.action) {
	case DefaultAllow:
		return allow("安全域默认放行: " + domain.code), true
	case DefaultDeny:
		return deny("安全域默认拒绝: " + domain.code), true
	}
	return Decision{}, false
}

// Version 返回当前快照版本（0 表示尚未加载）。
func (e *Engine) Version() int64 {
	if s := e.snap.Load(); s != nil {
		return s.version
	}
	return 0
}

// LoadedAt 返回快照加载时间。
func (e *Engine) LoadedAt() time.Time {
	if s := e.snap.Load(); s != nil {
		return s.loadedAt
	}
	return time.Time{}
}

// Fingerprint 返回当前快照的指纹。
func (e *Engine) Fingerprint() string {
	if s := e.snap.Load(); s != nil {
		return s.fingerprint
	}
	return ""
}

// Warnings 返回最近一次编译产生的告警副本。
func (e *Engine) Warnings() []string {
	s := e.snap.Load()
	if s == nil {
		return nil
	}
	return append([]string(nil), s.warnings...)
}

// RuleCount 返回快照内全部租户的规则总数。
func (e *Engine) RuleCount() int {
	s := e.snap.Load()
	if s == nil {
		return 0
	}
	n := 0
	for _, t := range s.tenants {
		n += len(t.rules)
	}
	return n
}

// Ready 表示引擎是否已发布可用快照。
func (e *Engine) Ready() bool {
	return e.snap.Load() != nil
}
