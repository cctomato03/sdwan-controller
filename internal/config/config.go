// Package config 集中定义配置结构与加载逻辑（yaml + 环境变量覆盖）。
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	App         App         `mapstructure:"app"`
	MySQL       MySQL       `mapstructure:"mysql"`
	Redis       Redis       `mapstructure:"redis"`
	JWT         JWT         `mapstructure:"jwt"`
	Auth        Auth        `mapstructure:"auth"`
	Upload      Upload      `mapstructure:"upload"`
	Storage     Storage     `mapstructure:"storage"`
	Log         Log         `mapstructure:"log"`
	Tenant      Tenant      `mapstructure:"tenant"`
	Metrics     Metrics     `mapstructure:"metrics"`
	Swagger     Swagger     `mapstructure:"swagger"`
	Scheduler   Scheduler   `mapstructure:"scheduler"`
	Integration Integration `mapstructure:"integration"`
	SDWAN       SDWAN       `mapstructure:"sdwan"`
}

// SDWAN SDWAN 产品配置：控制面与节点 Agent 共用同一份结构。
type SDWAN struct {
	// Enabled 是否启用 SDWAN 业务模块。
	Enabled bool `mapstructure:"enabled"`
	// RegionID 本控制器所属区域（多级控制器部署时标识层级/区域）。
	RegionID string `mapstructure:"region_id"`
	// RegionName 区域名称。
	RegionName string `mapstructure:"region_name"`
	// DataDir SDWAN 数据目录（PKI、Nebula 配置、审计 WAL 等）。
	DataDir string `mapstructure:"data_dir"`
	// NebulaBin Nebula 可执行文件路径；为空时使用同目录 ./nebula 或 PATH 中的 nebula。
	NebulaBin string `mapstructure:"nebula_bin"`
	// PublicURL 控制面对外地址（下发给 Agent）。
	PublicURL string `mapstructure:"public_url"`
	// EnrollmentTTL ZTP 入网令牌有效期。
	EnrollmentTTL time.Duration `mapstructure:"enrollment_ttl"`
	// PKISecret CA/节点私钥落库加密密钥。
	// 生产环境务必用环境变量 SDWAN__PKI_SECRET 覆盖；为空时回落到 jwt.secret。
	PKISecret string `mapstructure:"pki_secret"`
	// CryptoAlgorithm 落库密钥的加密算法：aes（默认，AES-256-GCM）| sm4（SM4-GCM）。
	// 切换算法只影响新写入，历史密文按版本号自动用原算法解密。
	CryptoAlgorithm string `mapstructure:"crypto_algorithm"`
	// InventoryRequired 入网设备必须先在库存台账登记（默认 false，兼容既有节点）。
	InventoryRequired bool `mapstructure:"inventory_required"`
	// PrivacyMask 采集数据/审计详情中的 IP 地址脱敏（指标 22）。
	// 开启后列表接口把 IPv4 最后一段替换为 x，原始数据仍按加密/租户隔离存储。
	PrivacyMask bool `mapstructure:"privacy_mask"`
	// Controller 控制面专属配置。
	Controller ControllerConfig `mapstructure:"controller"`
}

type ControllerConfig struct {
	// SyncPeers 上级/同级控制器同步地址列表（多级控制器）。
	SyncPeers []string `mapstructure:"sync_peers"`
	// SyncToken 控制器间同步共享密钥。
	SyncToken string `mapstructure:"sync_token"`
	// LeaderTTL 主控制器租约时长（HA）。
	LeaderTTL time.Duration `mapstructure:"leader_ttl"`
	// EnableNebula 是否由控制器托管 Nebula（进程/配置生成）。
	EnableNebula bool `mapstructure:"enable_nebula"`
	// RequireEnrollSignature 公开入网接口是否强制 HMAC 签名与时序/nonce 防重放。
	//
	// 默认关闭以兼容既有 Agent 与引导工具；开启后 /public/sdwan/enroll* 三个入口
	// 必须携带 timestamp/nonce/signature，签名密钥为入网令牌明文。
	RequireEnrollSignature bool `mapstructure:"require_enroll_signature"`
	// MTLS 管理通道双向 TLS（指标 12）：独立 HTTPS 监听 + 客户端证书校验。
	MTLS MTLSConfig `mapstructure:"mtls"`
	// HA 双活领导租约（指标 35/36）：启动后抢占区域租约并周期续约，
	// 仅主控执行跨控制器同步等控制任务；失去租约自动降级。
	HA HAConfig `mapstructure:"ha"`
}

// HAConfig 双活领导租约配置。
type HAConfig struct {
	Enabled bool          `mapstructure:"enabled"`
	TTL     time.Duration `mapstructure:"ttl"`
	// Holder 租约持有者标识；为空时使用 hostname:port。
	Holder string `mapstructure:"holder"`
}

// MTLSConfig 管理通道双向 TLS 配置。
type MTLSConfig struct {
	// Enabled 是否启用管理通道 mTLS（默认关闭，兼容纯 HTTP 部署）。
	Enabled bool `mapstructure:"enabled"`
	// Listen HTTPS 监听地址，默认 0.0.0.0:8443。
	Listen string `mapstructure:"listen"`
	// PublicURL 下发给 Agent 的管理通道地址；为空时由 sdwan.public_url 的主机名
	// 加 Listen 端口推导（如 https://controller:8443）。
	PublicURL string `mapstructure:"public_url"`
	// Hosts 服务端证书 SAN 列表；为空时自动加入 localhost/127.0.0.1/hostname/PublicURL 主机。
	Hosts []string `mapstructure:"hosts"`
	// CertFile/KeyFile 自定义服务端证书；为空时自动生成并持久化到 data_dir/controller-mtls。
	CertFile string `mapstructure:"cert_file"`
	KeyFile  string `mapstructure:"key_file"`
	// ServerCAFile 服务端证书的 CA（下发给 Agent 用于校验服务端）；为空时使用自动生成的 CA。
	ServerCAFile string `mapstructure:"server_ca_file"`
	// ClientCAFile 额外的客户端 CA；为空时仅使用各租户有效的管理面 CA（mgmt）。
	ClientCAFile string `mapstructure:"client_ca_file"`
}

// Integration 业务系统对接（开放接口）。
//
// 业务系统（OA/ERP/工单等）通过 `POST /api/v1/open/messages|todos` + `X-API-KEY`
// 把消息与待办推进本系统；biz_key 做幂等，重试安全。
type Integration struct {
	// Enabled 是否开放（默认关闭，未配置 key 时接口返回 404）
	Enabled bool `mapstructure:"enabled"`
	// APIKey 对接密钥（生产请用环境变量 APP__INTEGRATION__API_KEY 覆盖）
	APIKey string `mapstructure:"api_key"`
	// TenantID 开放接口写入的租户（默认 1）
	TenantID uint64 `mapstructure:"tenant_id"`
}

type App struct {
	Name          string   `mapstructure:"name"`
	Env           string   `mapstructure:"env"` // dev | test | prod
	Port          int      `mapstructure:"port"`
	Mode          string   `mapstructure:"mode"` // debug | release
	Timezone      string   `mapstructure:"timezone"`
	Lang          string   `mapstructure:"lang"`
	CorsOrigins   []string `mapstructure:"cors_origins"`
	AdminPassword string   `mapstructure:"admin_password"` // 仅用于首次初始化种子超管
}

type MySQL struct {
	// Driver 数据库驱动：mysql（默认）| sqlite（开箱即用，生产不推荐）。
	Driver          string `mapstructure:"driver"`
	DSN             string `mapstructure:"dsn"`
	SQLitePath      string `mapstructure:"sqlite_path"`
	MaxIdle         int    `mapstructure:"max_idle"`
	MaxOpen         int    `mapstructure:"max_open"`
	ConnMaxLifetime int    `mapstructure:"conn_max_lifetime_min"`
	SlowThresholdMS int    `mapstructure:"slow_threshold_ms"`
	AutoMigrate     bool   `mapstructure:"auto_migrate"`
	LogSQL          bool   `mapstructure:"log_sql"`
}

type Redis struct {
	Enabled  bool   `mapstructure:"enabled"`
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
	Prefix   string `mapstructure:"prefix"`
	PoolSize int    `mapstructure:"pool_size"`
	// Optional Redis 不可用时是否降级为进程内缓存（单机/演示）。
	Optional bool `mapstructure:"optional"`
}

type JWT struct {
	Secret     string        `mapstructure:"secret"`
	SecretPrev string        `mapstructure:"secret_previous"` // 轮换期兼容旧密钥
	AccessTTL  time.Duration `mapstructure:"access_ttl"`
	RefreshTTL time.Duration `mapstructure:"refresh_ttl"`
	Issuer     string        `mapstructure:"issuer"`
}

type Auth struct {
	SingleSession  bool `mapstructure:"single_session"`
	MaxFailCount   int  `mapstructure:"max_fail_count"`
	LockMinutes    int  `mapstructure:"lock_minutes"`
	CaptchaEnabled bool `mapstructure:"captcha_enabled"`
	PwdMinLen      int  `mapstructure:"pwd_min_len"`
	PwdExpireDays  int  `mapstructure:"pwd_expire_days"`
}

type Upload struct {
	MaxSizeMB int      `mapstructure:"max_size_mb"`
	AllowExt  []string `mapstructure:"allow_ext"`
}

type Storage struct {
	Type  string     `mapstructure:"type"` // local | oss
	Local LocalStore `mapstructure:"local"`
	OSS   OSSStore   `mapstructure:"oss"`
}

type LocalStore struct {
	BaseDir   string `mapstructure:"base_dir"`
	URLPrefix string `mapstructure:"url_prefix"`
}

type OSSStore struct {
	Endpoint   string `mapstructure:"endpoint"`
	Bucket     string `mapstructure:"bucket"`
	AccessKey  string `mapstructure:"access_key"`
	SecretKey  string `mapstructure:"secret_key"`
	Domain     string `mapstructure:"domain"`
	Private    bool   `mapstructure:"private"`
	SignExpire int    `mapstructure:"sign_expire"`
	// DirectUpload 允许前端直传：后端只签名，文件字节从浏览器直接进 OSS，
	// 省掉「浏览器 → 应用服务器 → OSS」的一次中转带宽。默认开启（仅 oss 类型生效）。
	DirectUpload bool `mapstructure:"direct_upload"`
	// VerifyExists 直传回执时是否向 OSS 校验对象真实存在（多一次 HEAD 请求，默认开启）。
	VerifyExists bool `mapstructure:"verify_exists"`
}

type Log struct {
	Level      string `mapstructure:"level"`
	Dir        string `mapstructure:"dir"`
	MaxSizeMB  int    `mapstructure:"max_size_mb"`
	MaxBackups int    `mapstructure:"max_backups"`
	MaxAgeDays int    `mapstructure:"max_age_days"`
	Console    bool   `mapstructure:"console"`
}

// Tenant 租户配置。说明：租户隔离随登录态常开（由 JWT 中的 tenantId 决定），
// 没有"关闭开关"，因此只保留默认租户 ID。
type Tenant struct {
	DefaultID uint64 `mapstructure:"default_id"`
}

// Metrics Prometheus 指标暴露配置。
type Metrics struct {
	Enabled bool   `mapstructure:"enabled"`
	Token   string `mapstructure:"token"` // 非空时抓取需带 X-Metrics-Token 头或 ?token=
}

// Swagger 在线接口文档配置（/swagger/index.html）。
type Swagger struct {
	Enabled bool   `mapstructure:"enabled"`
	Title   string `mapstructure:"title"`
	Desc    string `mapstructure:"desc"`
}

type Scheduler struct {
	Enabled  bool `mapstructure:"enabled"`
	PoolSize int  `mapstructure:"pool_size"`
	// ShellEnabled 是否允许创建/执行「Shell 脚本」型定时任务。
	// 默认关闭：开启后等于允许后台用户在本机执行任意命令，必须在明确需要时才打开。
	ShellEnabled bool `mapstructure:"shell_enabled"`
}

// Load 读取配置文件并应用环境变量覆盖（APP__MYSQL__DSN 形式）。
func Load(path string) (*Config, error) {
	v := viper.New()
	setDefaults(v)
	v.SetConfigFile(path)
	v.SetConfigType("yaml")

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("读取配置文件 %s 失败: %w", path, err)
	}

	// 环境变量覆盖：APP__<配置路径，层级用 __ 分隔>，例如
	//   APP__MYSQL__DSN、APP__APP__PORT、APP__STORAGE__OSS__BUCKET
	// 注意：不用 viper 的 SetEnvPrefix/AutomaticEnv —— 它拼出的名字是 APP_APP__PORT，
	// 且 Unmarshal 读不到"仅来自环境变量"的键，容器部署时覆盖会全部失效。
	applyEnvOverrides(v)

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("解析配置失败: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// envPrefix 环境变量前缀（层级分隔符为 __）。
const envPrefix = "APP__"

func applyEnvOverrides(v *viper.Viper) {
	for _, kv := range os.Environ() {
		i := strings.Index(kv, "=")
		if i <= 0 {
			continue
		}
		name, val := kv[:i], kv[i+1:]
		if !strings.HasPrefix(name, envPrefix) {
			continue
		}
		key := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(name, envPrefix), "__", "."))
		if key == "" {
			continue
		}
		// 切片类型（如 app.cors_origins）用逗号分隔
		if _, ok := v.Get(key).([]string); ok {
			parts := strings.Split(val, ",")
			out := make([]string, 0, len(parts))
			for _, p := range parts {
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, p)
				}
			}
			v.Set(key, out)
			continue
		}
		v.Set(key, val)
	}
}

func (c *Config) validate() error {
	switch strings.ToLower(c.MySQL.Driver) {
	case "", "mysql":
		c.MySQL.Driver = "mysql"
		if c.MySQL.DSN == "" {
			return fmt.Errorf("mysql.dsn 不能为空")
		}
	case "sqlite":
		if c.MySQL.SQLitePath == "" {
			c.MySQL.SQLitePath = "./data/sdwan.db"
		}
	default:
		return fmt.Errorf("mysql.driver 仅支持 mysql / sqlite，当前: %s", c.MySQL.Driver)
	}
	if c.JWT.Secret == "" {
		return fmt.Errorf("jwt.secret 不能为空（生产环境请通过环境变量 APP__JWT__SECRET 注入）")
	}
	if c.App.Port <= 0 {
		c.App.Port = 8080
	}
	if c.SDWAN.DataDir == "" {
		c.SDWAN.DataDir = "./data/sdwan"
	}
	if c.SDWAN.RegionID == "" {
		c.SDWAN.RegionID = "region-default"
	}
	if c.SDWAN.EnrollmentTTL <= 0 {
		c.SDWAN.EnrollmentTTL = 24 * time.Hour
	}
	if c.SDWAN.PKISecret == "" {
		// 复用 JWT 密钥作为落库加密密钥的派生输入；生产应显式配置独立密钥。
		c.SDWAN.PKISecret = c.JWT.Secret
	}
	switch strings.ToLower(strings.TrimSpace(c.SDWAN.CryptoAlgorithm)) {
	case "", "aes", "aes-256-gcm":
		c.SDWAN.CryptoAlgorithm = "aes"
	case "sm4", "sm4-gcm":
		c.SDWAN.CryptoAlgorithm = "sm4"
	default:
		return fmt.Errorf("sdwan.crypto_algorithm 仅支持 aes / sm4，当前: %s", c.SDWAN.CryptoAlgorithm)
	}
	if c.SDWAN.Controller.LeaderTTL <= 0 {
		c.SDWAN.Controller.LeaderTTL = 15 * time.Second
	}
	if c.SDWAN.Controller.HA.TTL <= 0 {
		c.SDWAN.Controller.HA.TTL = c.SDWAN.Controller.LeaderTTL
	}
	if c.SDWAN.Controller.HA.TTL < 5*time.Second || c.SDWAN.Controller.HA.TTL > 10*time.Minute {
		return fmt.Errorf("sdwan.controller.ha.ttl 必须在 5s-10min 之间")
	}
	if c.SDWAN.Controller.MTLS.Enabled {
		if c.SDWAN.Controller.MTLS.Listen == "" {
			c.SDWAN.Controller.MTLS.Listen = "0.0.0.0:8443"
		}
		if c.SDWAN.Controller.MTLS.PublicURL == "" {
			host := "127.0.0.1"
			if u, err := url.Parse(c.SDWAN.PublicURL); err == nil && u.Hostname() != "" {
				host = u.Hostname()
			}
			_, port, err := net.SplitHostPort(c.SDWAN.Controller.MTLS.Listen)
			if err != nil || port == "" {
				port = "8443"
			}
			c.SDWAN.Controller.MTLS.PublicURL = "https://" + net.JoinHostPort(host, port)
		}
	}
	loc, err := time.LoadLocation(c.App.Timezone)
	if err != nil {
		return fmt.Errorf("app.timezone 非法: %w", err)
	}
	time.Local = loc
	if c.App.Env == "prod" && c.Auth.CaptchaEnabled == false {
		// 生产环境建议开启验证码，仅提示不阻断
		fmt.Println("[WARN] 生产环境未开启登录验证码，请确认是否合理")
	}
	return nil
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("app.name", "sdwan")
	v.SetDefault("app.env", "dev")
	v.SetDefault("app.port", 8080)
	v.SetDefault("app.mode", "debug")
	v.SetDefault("app.timezone", "Asia/Shanghai")
	v.SetDefault("app.lang", "zh-CN")
	v.SetDefault("app.cors_origins", []string{"http://localhost:5173", "http://127.0.0.1:5173"})

	v.SetDefault("mysql.driver", "mysql")
	v.SetDefault("mysql.sqlite_path", "./data/sdwan.db")
	v.SetDefault("mysql.max_idle", 10)
	v.SetDefault("mysql.max_open", 100)
	v.SetDefault("mysql.conn_max_lifetime_min", 60)
	v.SetDefault("mysql.slow_threshold_ms", 200)
	v.SetDefault("mysql.auto_migrate", true)

	v.SetDefault("redis.enabled", true)
	v.SetDefault("redis.addr", "127.0.0.1:6379")
	v.SetDefault("redis.prefix", "sdwan:")
	v.SetDefault("redis.pool_size", 50)
	// 默认允许降级：本机无 Redis 时使用进程内缓存，保证开箱即跑；生产建议显式关闭。
	v.SetDefault("redis.optional", true)

	v.SetDefault("jwt.access_ttl", 2*time.Hour)
	v.SetDefault("jwt.refresh_ttl", 168*time.Hour)
	v.SetDefault("jwt.issuer", "sdwan")

	v.SetDefault("auth.max_fail_count", 5)
	v.SetDefault("auth.lock_minutes", 10)
	v.SetDefault("auth.captcha_enabled", true)
	v.SetDefault("auth.captcha_after_fail", 3)
	v.SetDefault("auth.pwd_min_len", 8)
	v.SetDefault("auth.pwd_expire_days", 0)

	v.SetDefault("upload.max_size_mb", 20)
	v.SetDefault("upload.allow_ext", []string{"jpg", "jpeg", "png", "gif", "webp", "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "zip", "txt", "mp4"})

	v.SetDefault("storage.type", "local")
	v.SetDefault("storage.local.base_dir", "./storage")
	v.SetDefault("storage.local.url_prefix", "/static")
	// OSS 直传：默认开启（仅 storage.type=oss 时生效），回执默认校验对象存在
	v.SetDefault("storage.oss.direct_upload", true)
	v.SetDefault("storage.oss.verify_exists", true)
	v.SetDefault("storage.oss.sign_expire", 900)

	v.SetDefault("log.level", "info")
	v.SetDefault("log.dir", "./logs")
	v.SetDefault("log.max_size_mb", 100)
	v.SetDefault("log.max_backups", 30)
	v.SetDefault("log.max_age_days", 30)
	v.SetDefault("log.console", true)

	v.SetDefault("tenant.enabled", true)
	v.SetDefault("tenant.default_id", 1)
	v.SetDefault("tenant.header_key", "X-Tenant-Id")
	v.SetDefault("tenant.field_enabled", true)

	v.SetDefault("integration.enabled", false)
	v.SetDefault("integration.tenant_id", 1)

	v.SetDefault("scheduler.enabled", true)
	v.SetDefault("scheduler.pool_size", 10)
	// Shell 脚本型定时任务默认关闭（等于允许后台执行任意命令）
	v.SetDefault("scheduler.shell_enabled", false)

	// SDWAN
	v.SetDefault("sdwan.enabled", true)
	v.SetDefault("sdwan.region_id", "region-default")
	v.SetDefault("sdwan.region_name", "默认区域")
	v.SetDefault("sdwan.data_dir", "./data/sdwan")
	v.SetDefault("sdwan.crypto_algorithm", "aes")
	v.SetDefault("sdwan.privacy_mask", false)
	v.SetDefault("sdwan.inventory_required", false)
	v.SetDefault("sdwan.enrollment_ttl", 24*time.Hour)
	v.SetDefault("sdwan.agent.heartbeat_interval", 15*time.Second)
	v.SetDefault("sdwan.agent.manage_nebula", true)
	v.SetDefault("sdwan.controller.leader_ttl", 15*time.Second)
	v.SetDefault("sdwan.controller.enable_nebula", false)
	// 默认不强制签名，避免既有 Agent/引导工具升级顺序被打断；生产建议开启。
	v.SetDefault("sdwan.controller.require_enroll_signature", false)
	v.SetDefault("sdwan.controller.mtls.enabled", false)
	v.SetDefault("sdwan.controller.mtls.listen", "0.0.0.0:8443")
	v.SetDefault("sdwan.controller.ha.enabled", false)
}
