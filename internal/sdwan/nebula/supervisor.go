package nebula

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ErrClosed 表示管理器已关闭，不再接受新实例。
var ErrClosed = errors.New("nebula 实例管理器已关闭")

// 实例状态。
const (
	StateStopped    = "stopped"
	StateStarting   = "starting"
	StateRunning    = "running"
	StateRestarting = "restarting"
	StateFailed     = "failed"
)

// ProcSpec 是启动一个 Nebula 实例进程所需的全部信息。
type ProcSpec struct {
	Key        string
	Binary     string
	ConfigPath string
	WorkDir    string
	LogPath    string
	Args       []string
	Env        []string
}

// Handle 是一个已启动进程的句柄。Wait 必须被调用以回收进程；实现保证
// 重复调用是安全的（只有第一次真正回收）。
type Handle interface {
	PID() int
	Wait() error
	Signal(os.Signal) error
}

// groupSignaler 由以独立进程组启动的句柄实现。管理器通过它把信号发给
// 整个进程组，避免 nebula 派生的子进程残留。
type groupSignaler interface {
	SignalGroup(os.Signal) error
}

// Runner 抽象进程启动方式，便于测试与替换实现（例如 systemd-run）。
type Runner interface {
	Start(ctx context.Context, spec ProcSpec) (Handle, error)
}

// ExecRunner 用 os/exec 启动真实的 Nebula 进程。
//
// 优雅停止依赖 SIGINT（Nebula 收到后关闭 tun 再退出）；WaitDelay 到期后
// 由 os/exec 升级为 SIGKILL，避免残留进程占住 tun 设备。
type ExecRunner struct{}

// Start 启动一个进程。进程输出追加写入 spec.LogPath（为空则丢弃）。
func (ExecRunner) Start(ctx context.Context, spec ProcSpec) (Handle, error) {
	binary := strings.TrimSpace(spec.Binary)
	if binary == "" {
		return nil, fmt.Errorf("实例 %s 未配置 nebula 可执行文件", spec.Key)
	}
	configPath := strings.TrimSpace(spec.ConfigPath)
	if configPath == "" {
		return nil, fmt.Errorf("实例 %s 缺少配置文件路径", spec.Key)
	}

	args := make([]string, 0, len(spec.Args)+2)
	args = append(args, "-config", configPath)
	args = append(args, spec.Args...)
	cmd := exec.CommandContext(ctx, binary, args...)
	if spec.WorkDir != "" {
		cmd.Dir = spec.WorkDir
	}
	if len(spec.Env) > 0 {
		cmd.Env = append(os.Environ(), spec.Env...)
	}

	var logFile *os.File
	if logPath := strings.TrimSpace(spec.LogPath); logPath != "" {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o750); err != nil {
			return nil, fmt.Errorf("实例 %s 创建日志目录: %w", spec.Key, err)
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
		if err != nil {
			return nil, fmt.Errorf("实例 %s 打开日志文件: %w", spec.Key, err)
		}
		logFile = f
		cmd.Stdout = f
		cmd.Stderr = f
	}

	// Nebula 收到 SIGINT 会优雅关闭；WaitDelay 到期后 os/exec 补发 SIGKILL。
	// 进程以独立进程组启动，因此这里连同进程组一起通知。
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := groupSignal(cmd.Process.Pid, syscall.SIGINT); err == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGINT)
	}
	cmd.WaitDelay = 5 * time.Second

	// 独立进程组便于停止/清理时连同子进程一起结束；Linux 上父进程退出
	// 会向子进程发送 SIGKILL，避免留下持有 tun 设备的孤儿进程。
	applyProcAttr(cmd)

	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, fmt.Errorf("实例 %s 启动 nebula: %w", spec.Key, err)
	}

	h := &execHandle{cmd: cmd, log: logFile}
	if cmd.Process != nil {
		h.pid = cmd.Process.Pid
	}
	return h, nil
}

type execHandle struct {
	cmd  *exec.Cmd
	log  *os.File
	pid  int
	once sync.Once
	err  error
}

func (h *execHandle) PID() int { return h.pid }

// Wait 回收进程并关闭日志文件。重复调用返回首次的结果。
func (h *execHandle) Wait() error {
	h.once.Do(func() {
		h.err = h.cmd.Wait()
		if h.log != nil {
			_ = h.log.Close()
		}
	})
	return h.err
}

func (h *execHandle) Signal(sig os.Signal) error {
	if h.cmd.Process == nil {
		return fmt.Errorf("进程尚未启动")
	}
	return h.cmd.Process.Signal(sig)
}

// SignalGroup 向整个进程组发送信号。进程以 Setpgid 启动，负号 PID 即组长。
func (h *execHandle) SignalGroup(sig os.Signal) error {
	s, ok := sig.(syscall.Signal)
	if !ok {
		return fmt.Errorf("不支持的信号类型 %T", sig)
	}
	if h.pid <= 0 {
		return fmt.Errorf("进程尚未启动")
	}
	return groupSignal(h.pid, s)
}

// RestartPolicy 控制崩溃后的重启行为。
type RestartPolicy struct {
	// MaxAttempts 是连续失败的最大次数，达到后实例进入 failed 状态。
	MaxAttempts int
	// BaseDelay / MaxDelay 是指数退避的起点与上限。
	BaseDelay time.Duration
	MaxDelay  time.Duration
	// StableAfter 表示进程存活超过该时长后，失败计数归零。
	StableAfter time.Duration
	// StopGrace 是收到 SIGINT 后等待退出、再发 SIGKILL 的宽限时间。
	StopGrace time.Duration
}

// DefaultRestartPolicy 返回默认策略。
func DefaultRestartPolicy() RestartPolicy {
	return RestartPolicy{
		MaxAttempts: 5,
		BaseDelay:   200 * time.Millisecond,
		MaxDelay:    10 * time.Second,
		StableAfter: 60 * time.Second,
		StopGrace:   5 * time.Second,
	}
}

func (p RestartPolicy) normalized() RestartPolicy {
	d := DefaultRestartPolicy()
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = d.MaxAttempts
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = d.BaseDelay
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = d.MaxDelay
	}
	if p.MaxDelay < p.BaseDelay {
		p.MaxDelay = p.BaseDelay
	}
	if p.StableAfter < 0 {
		p.StableAfter = d.StableAfter
	}
	if p.StopGrace <= 0 {
		p.StopGrace = d.StopGrace
	}
	return p
}

// Option 配置 Manager。
type Option func(*Manager)

// WithRunner 替换进程启动实现。
func WithRunner(r Runner) Option {
	return func(m *Manager) {
		if r != nil {
			m.runner = r
		}
	}
}

// WithRestartPolicy 覆盖默认重启策略。
func WithRestartPolicy(p RestartPolicy) Option {
	return func(m *Manager) { m.policy = p }
}

// WithClock 替换时钟，便于测试。
func WithClock(now func() time.Time) Option {
	return func(m *Manager) {
		if now != nil {
			m.now = now
		}
	}
}

// Manager 在节点上守护本机所有 Nebula 实例进程（一个虚拟网络一个进程）。
//
// 不同实例拥有独立的目录、tun 设备与 PKI，进程互相独立：单个实例崩溃、
// 重启或停止都不影响其它实例（指标 13/14/15）。
type Manager struct {
	binary string
	root   string
	runner Runner
	policy RestartPolicy
	now    func() time.Time

	baseCtx    context.Context
	baseCancel context.CancelFunc

	// applyMu 串行化 Apply/Ensure/Stop/StopAll/Close 的业务阶段
	// （prepare → 校验 → 停止旧进程 → 启动新进程），避免并发下发对同一
	// 实例同时拉起多个进程。m.mu 只保护实例表与字段，不跨阻塞操作持有。
	applyMu sync.Mutex

	mu     sync.Mutex
	insts  map[string]*instance
	closed bool
}

// NewManager 创建管理器。binary 为 nebula 可执行文件，root 为实例根目录。
func NewManager(binary, root string, opts ...Option) *Manager {
	baseCtx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		binary:     strings.TrimSpace(binary),
		root:       strings.TrimSpace(root),
		runner:     ExecRunner{},
		policy:     DefaultRestartPolicy(),
		now:        time.Now,
		baseCtx:    baseCtx,
		baseCancel: cancel,
		insts:      make(map[string]*instance),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	m.policy = m.policy.normalized()
	return m
}

type instance struct {
	key  string
	orig InstanceSpec
	spec *preparedInstance

	ctx    context.Context
	cancel context.CancelFunc

	// stopping 表示该实例正在被停止/替换，运行循环看到后不再重启。
	stopping bool
	handle   Handle
	// exited 在 handle.Wait 返回后关闭；done 在运行循环退出后关闭。
	exited chan struct{}
	done   chan struct{}

	pid       int
	restarts  int
	startedAt time.Time
	lastErr   string
	state     string
}

// InstanceState 是实例对外暴露的观测快照。
type InstanceState struct {
	Key         string
	TenantID    uint64
	NodeID      uint64
	NetworkID   uint64
	NetworkCode string
	TunDev      string
	State       string
	PID         int
	Restarts    int
	StartedAt   time.Time
	LastErr     string
}

// ApplyResult 汇总一次 Apply 的变更。
type ApplyResult struct {
	Started   int
	Restarted int
	Stopped   int
	Unchanged int
	Errors    []string
}

// Apply 把本机实例集合调整到恰好等于 specs。
//
// 语义：
//   - 指纹未变且磁盘内容未变 → 保持进程不动（Unchanged）；
//   - 指纹变化 → 先停掉旧进程并等待其真正退出（避免占用同一 tun 设备），
//     再启动新进程（Restarted）；
//   - specs 中不存在的实例 → 停止（Stopped）；
//   - 某个 spec 校验失败 → 记录错误；若该键已有实例在运行，保留旧实例，
//     不因一份非法的新配置把好用的实例拆掉。
func (m *Manager) Apply(ctx context.Context, specs []InstanceSpec) (ApplyResult, error) {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	return m.applyLocked(ctx, specs)
}

// applyLocked 是 Apply 的主体，要求调用方持有 m.applyMu。
func (m *Manager) applyLocked(ctx context.Context, specs []InstanceSpec) (ApplyResult, error) {
	var res ApplyResult
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}

	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return res, ErrClosed
	}

	// 落盘与校验在锁外完成：磁盘 I/O 不应阻塞其它实例的状态查询。
	prepared := make([]*preparedInstance, 0, len(specs))
	failed := make(map[string]struct{})
	seen := make(map[string]struct{}, len(specs))
	for _, sp := range specs {
		normalized := sp
		normalized.normalize(m.root)
		key := normalized.Key()
		if _, dup := seen[key]; dup {
			res.Errors = append(res.Errors, fmt.Sprintf("实例 %s 在本次下发中重复", key))
			failed[key] = struct{}{}
			continue
		}
		seen[key] = struct{}{}

		p, err := sp.prepare(m.root)
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
			failed[key] = struct{}{}
			continue
		}
		p.orig = sp
		prepared = append(prepared, p)
	}
	// 全部 spec 都非法时不停止任何实例：宁可不升级，也不要把节点搞空。
	if len(prepared) == 0 && len(res.Errors) > 0 {
		return res, nil
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return res, ErrClosed
	}
	desired := make(map[string]*preparedInstance, len(prepared))
	order := make([]string, 0, len(prepared))
	for _, p := range prepared {
		desired[p.key] = p
		order = append(order, p.key)
	}

	replaced := make(map[string]bool, len(order))
	var toStop []*instance
	for key, inst := range m.insts {
		if _, bad := failed[key]; bad {
			continue // 新配置非法，保留正在运行的旧实例
		}
		p, want := desired[key]
		// keep-alive 捷径只在实例确实活着时成立：配置未变但实例已 failed
		// 或进程已退出时，必须走重建流程重新 run()，不能假装 Unchanged。
		if want && p.fingerprint == inst.spec.fingerprint && !p.changed && instanceHealthyLocked(inst) {
			res.Unchanged++
			continue
		}
		if want {
			replaced[key] = true
		} else {
			res.Stopped++
		}
		inst.stopping = true
		inst.state = StateStopped
		inst.cancel()
		delete(m.insts, key)
		toStop = append(toStop, inst)
	}
	m.mu.Unlock()

	// 必须先等旧进程退出并回收，再启动新进程：同一实例会复用同一个 tun
	// 设备名，两个进程同时存在会导致设备创建失败。
	for _, inst := range toStop {
		m.terminate(inst)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return res, ErrClosed
	}
	var toRun []*instance
	for _, key := range order {
		if _, exists := m.insts[key]; exists {
			continue
		}
		p := desired[key]
		instCtx, cancel := context.WithCancel(m.baseCtx)
		inst := &instance{
			key:    key,
			orig:   p.orig,
			spec:   p,
			ctx:    instCtx,
			cancel: cancel,
			exited: make(chan struct{}),
			done:   make(chan struct{}),
			state:  StateStarting,
		}
		m.insts[key] = inst
		toRun = append(toRun, inst)
		if replaced[key] {
			res.Restarted++
		} else {
			res.Started++
		}
	}
	m.mu.Unlock()

	for _, inst := range toRun {
		go m.run(inst)
	}
	return res, nil
}

// Ensure 只增量维护给定的实例：本次未提及的已有实例保持不变。
func (m *Manager) Ensure(ctx context.Context, specs ...InstanceSpec) (ApplyResult, error) {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ApplyResult{}, ErrClosed
	}
	overridden := make(map[string]struct{}, len(specs))
	for _, sp := range specs {
		normalized := sp
		normalized.normalize(m.root)
		overridden[normalized.Key()] = struct{}{}
	}
	merged := make([]InstanceSpec, 0, len(m.insts)+len(specs))
	for _, inst := range m.insts {
		if _, ok := overridden[inst.key]; ok {
			continue
		}
		merged = append(merged, inst.orig)
	}
	m.mu.Unlock()

	merged = append(merged, specs...)
	// 已持有 applyMu，必须调用假定持锁的版本，否则自锁。
	return m.applyLocked(ctx, merged)
}

// Stop 停止并移除单个实例。实例不存在时返回 nil（幂等）。
func (m *Manager) Stop(key string) error {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	return m.stopLocked(key)
}

// stopLocked 是 Stop 的主体，要求调用方持有 m.applyMu。
func (m *Manager) stopLocked(key string) error {
	key = strings.TrimSpace(key)
	m.mu.Lock()
	inst, ok := m.insts[key]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	inst.stopping = true
	inst.state = StateStopped
	inst.cancel()
	delete(m.insts, key)
	m.mu.Unlock()

	m.terminate(inst)
	return nil
}

// StopAll 停止本机全部实例（管理器仍可继续使用）。
func (m *Manager) StopAll() {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	m.stopAllLocked()
}

// stopAllLocked 要求调用方持有 m.applyMu。
func (m *Manager) stopAllLocked() {
	m.mu.Lock()
	all := make([]*instance, 0, len(m.insts))
	for key, inst := range m.insts {
		inst.stopping = true
		inst.state = StateStopped
		inst.cancel()
		delete(m.insts, key)
		all = append(all, inst)
	}
	m.mu.Unlock()

	for _, inst := range all {
		m.terminate(inst)
	}
}

// Close 停止全部实例并释放管理器。重复调用安全。
func (m *Manager) Close() error {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	all := make([]*instance, 0, len(m.insts))
	for key, inst := range m.insts {
		inst.stopping = true
		inst.state = StateStopped
		delete(m.insts, key)
		all = append(all, inst)
	}
	m.mu.Unlock()

	for _, inst := range all {
		m.terminate(inst)
	}
	m.baseCancel()
	return nil
}

// State 返回单个实例状态。
func (m *Manager) State(key string) (InstanceState, bool) {
	key = strings.TrimSpace(key)
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.insts[key]
	if !ok {
		return InstanceState{}, false
	}
	return inst.snapshot(), true
}

// States 返回全部实例状态，按 Key 排序，便于稳定输出与比对。
func (m *Manager) States() []InstanceState {
	m.mu.Lock()
	out := make([]InstanceState, 0, len(m.insts))
	for _, inst := range m.insts {
		out = append(out, inst.snapshot())
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// snapshot 要求调用方持有 m.mu。
func (inst *instance) snapshot() InstanceState {
	return InstanceState{
		Key:         inst.key,
		TenantID:    inst.spec.tenantID,
		NodeID:      inst.spec.nodeID,
		NetworkID:   inst.spec.networkID,
		NetworkCode: inst.spec.networkCode,
		TunDev:      inst.spec.tunDev,
		State:       inst.state,
		PID:         inst.pid,
		Restarts:    inst.restarts,
		StartedAt:   inst.startedAt,
		LastErr:     inst.lastErr,
	}
}

// instanceHealthyLocked 判断实例是否仍由当前进程/运行循环维持。
//
// 要求调用方持有 m.mu。只有 running/starting 才可能返回 true：
//   - running：句柄存在且 Wait 尚未返回（exited 未关闭）；
//   - starting：运行循环仍在（done 未关闭），进程可能尚未登记句柄。
//
// failed/stopped/restarting 一律视为不健康，交给 Apply 重建。
func instanceHealthyLocked(inst *instance) bool {
	switch inst.state {
	case StateRunning:
		return inst.handle != nil && !chanClosed(inst.exited)
	case StateStarting:
		return !chanClosed(inst.done)
	default:
		return false
	}
}

// chanClosed 非阻塞判断 channel 是否已关闭；nil 视为已关闭。
func chanClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// run 是单个实例的守护循环：启动 → 等待退出 → 退避重启，直到被停止或
// 连续失败达到上限。
//
// 约束：绝不在持有 m.mu 时调用 handle.Wait（它会阻塞到进程退出）。
func (m *Manager) run(inst *instance) {
	defer close(inst.done)

	failures := 0
	delay := m.policy.BaseDelay
	for {
		if inst.ctx.Err() != nil {
			m.markStopped(inst)
			return
		}

		m.setState(inst, StateStarting)
		// 启动前对账：上次管理器可能异常退出，留下仍持有 tun 设备的孤儿
		// 进程。状态文件里的 pid 仍存活时先杀掉整个进程组再启动。
		m.reconcileOrphan(inst.spec.dir)

		exited := make(chan struct{})
		spec := ProcSpec{
			Key:        inst.key,
			Binary:     m.binary,
			ConfigPath: inst.spec.configPath,
			WorkDir:    inst.spec.dir,
			LogPath:    filepath.Join(inst.spec.dir, "nebula.log"),
		}
		h, err := m.runner.Start(inst.ctx, spec)
		if err != nil {
			failures++
			m.recordStartFailure(inst, err)
			if m.isStopping(inst) {
				m.markStopped(inst)
				return
			}
			if failures >= m.policy.MaxAttempts {
				m.markFailed(inst)
				return
			}
			m.setState(inst, StateRestarting)
			if !sleepCtx(inst.ctx, delay) {
				m.markStopped(inst)
				return
			}
			delay = nextDelay(delay, m.policy.MaxDelay)
			continue
		}

		// 无论实例是否正在被停止，句柄都必须登记并 Wait 一次，否则进程
		// 无法回收（os/exec 只在 Wait 时 reap）。
		m.mu.Lock()
		inst.handle = h
		inst.exited = exited
		inst.pid = h.PID()
		inst.startedAt = m.now()
		inst.lastErr = ""
		stopping := inst.stopping || m.closed
		if !stopping {
			inst.state = StateRunning
		}
		startedAt := inst.startedAt
		pid := inst.pid
		m.mu.Unlock()

		if stopping {
			signalProcess(h, syscall.SIGINT)
		} else {
			// 持久化进程状态，供下一次管理器启动时对账清理孤儿。
			_, grouped := h.(groupSignaler)
			_ = writeProcState(inst.spec.dir, procStateFile{
				PID:         pid,
				StartedAt:   startedAt,
				Fingerprint: inst.spec.fingerprint,
				Group:       grouped,
			})
		}

		err = h.Wait()
		close(exited)

		m.mu.Lock()
		inst.handle = nil
		inst.pid = 0
		stopping = inst.stopping || m.closed
		uptime := m.now().Sub(inst.startedAt)
		if stopping {
			inst.state = StateStopped
		}
		m.mu.Unlock()

		if stopping || inst.ctx.Err() != nil {
			m.markStopped(inst)
			return
		}

		m.mu.Lock()
		inst.restarts++
		if err != nil {
			inst.lastErr = err.Error()
		} else {
			inst.lastErr = "nebula 进程意外退出"
		}
		m.mu.Unlock()

		// 存活足够久说明上次配置是可用的，失败计数重新开始。
		if uptime >= m.policy.StableAfter {
			failures = 0
			delay = m.policy.BaseDelay
		}
		failures++
		if failures >= m.policy.MaxAttempts {
			m.markFailed(inst)
			return
		}
		m.setState(inst, StateRestarting)
		if !sleepCtx(inst.ctx, delay) {
			m.markStopped(inst)
			return
		}
		delay = nextDelay(delay, m.policy.MaxDelay)
	}
}

// reconcileOrphan 依据状态文件清理上一次管理器遗留的孤儿进程组。
//
// 只有状态文件标记了 Group（由本管理器的 ExecRunner 以独立进程组启动）
// 且 pid 仍存活时才发信号，避免误杀复用该 pid 的无关进程。
func (m *Manager) reconcileOrphan(dir string) {
	st, ok := readProcState(dir)
	if !ok {
		return
	}
	if !st.Group || st.PID <= 0 || !processAlive(st.PID) {
		removeProcState(dir)
		return
	}
	_ = groupSignal(st.PID, syscall.SIGKILL)
	deadline := m.now().Add(m.policy.StopGrace)
	for processAlive(st.PID) && m.now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	removeProcState(dir)
}

// terminate 停止实例并等待其进程与运行循环退出，全程有界。
//
// 对以独立进程组启动的子进程，信号发往整个进程组：先 SIGINT 让 Nebula
// 优雅关闭 tun，超时后 SIGKILL 连子进程一起清理。
func (m *Manager) terminate(inst *instance) {
	inst.cancel()

	m.mu.Lock()
	h := inst.handle
	exited := inst.exited
	m.mu.Unlock()

	if h != nil {
		signalProcess(h, syscall.SIGINT)
		if !waitClosed(exited, m.policy.StopGrace) {
			signalProcess(h, syscall.SIGKILL)
			waitClosed(exited, m.policy.StopGrace*2)
		}
	}
	// 兜底：确保运行循环已经退出，避免它继续拉起新进程。
	waitClosed(inst.done, m.policy.StopGrace*2)
	// 正常停止后清理状态文件，下一次启动不应把已退出的 pid 当孤儿。
	removeProcState(inst.spec.dir)
}

// signalProcess 优先向整个进程组发信号；句柄不支持时退化为单进程信号。
func signalProcess(h Handle, sig os.Signal) {
	if h == nil {
		return
	}
	if gs, ok := h.(groupSignaler); ok {
		if err := gs.SignalGroup(sig); err == nil {
			return
		}
	}
	_ = h.Signal(sig)
}

func (m *Manager) markStopped(inst *instance) {
	m.mu.Lock()
	inst.state = StateStopped
	inst.pid = 0
	inst.handle = nil
	m.mu.Unlock()
	removeProcState(inst.spec.dir)
}

func (m *Manager) markFailed(inst *instance) {
	m.mu.Lock()
	if inst.stopping || m.closed {
		inst.state = StateStopped
	} else {
		inst.state = StateFailed
	}
	inst.pid = 0
	inst.handle = nil
	m.mu.Unlock()
}

func (m *Manager) setState(inst *instance, state string) {
	m.mu.Lock()
	if !inst.stopping && !m.closed {
		inst.state = state
	}
	m.mu.Unlock()
}

func (m *Manager) recordStartFailure(inst *instance, err error) {
	m.mu.Lock()
	inst.lastErr = err.Error()
	inst.pid = 0
	m.mu.Unlock()
}

func (m *Manager) isStopping(inst *instance) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return inst.stopping || m.closed
}

// procStateFileName 是实例目录内持久化进程状态的固定文件名。
const procStateFileName = ".proc.json"

// procStateFile 记录成功启动的进程信息，供管理器重启后对账：
// pid 仍存活说明上一次异常退出留下了孤儿，需要连同进程组清理。
type procStateFile struct {
	PID         int       `json:"pid"`
	StartedAt   time.Time `json:"started_at"`
	Fingerprint string    `json:"fingerprint"`
	// Group 表示进程以独立进程组启动；为 false 时（例如测试替身）
	// 对账只删除状态文件，绝不向未知 pid 发信号。
	Group bool `json:"group"`
}

func procStatePath(dir string) string {
	return filepath.Join(dir, procStateFileName)
}

// writeProcState 原子写入状态文件（临时文件 → fsync → rename）。
func writeProcState(dir string, st procStateFile) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+procStateFileName+".tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, procStatePath(dir))
}

// readProcState 读取状态文件。不存在或内容损坏时返回 false。
func readProcState(dir string) (procStateFile, bool) {
	data, err := os.ReadFile(procStatePath(dir))
	if err != nil {
		return procStateFile{}, false
	}
	var st procStateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return procStateFile{}, false
	}
	return st, true
}

func removeProcState(dir string) {
	_ = os.Remove(procStatePath(dir))
}

// waitClosed 在 d 时间内等待 ch 关闭。ch 为 nil 视为已关闭。
func waitClosed(ch <-chan struct{}, d time.Duration) bool {
	if ch == nil {
		return true
	}
	if d <= 0 {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return true
	case <-t.C:
		return false
	}
}

// sleepCtx 睡眠 d，期间 ctx 取消则立即返回 false。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// nextDelay 指数退避并封顶。
func nextDelay(d, max time.Duration) time.Duration {
	if d <= 0 {
		d = DefaultRestartPolicy().BaseDelay
	}
	d *= 2
	if max > 0 && d > max {
		d = max
	}
	return d
}
