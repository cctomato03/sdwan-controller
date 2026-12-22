// Package bootstrap 应用装配：配置 → 日志 → 数据库 → 缓存 → 迁移 → 种子 → 路由 → HTTP 服务。
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	base64Captcha "github.com/mojocn/base64Captcha"
	"github.com/redis/go-redis/v9"

	"github.com/cctomato03/sdwan-controller/internal/api"
	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/database"
	"github.com/cctomato03/sdwan-controller/internal/logger"
	"github.com/cctomato03/sdwan-controller/internal/migrate"
	"github.com/cctomato03/sdwan-controller/internal/repository"
	"github.com/cctomato03/sdwan-controller/internal/router"
	"github.com/cctomato03/sdwan-controller/internal/scheduler"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/ipam"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/pki"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
	"github.com/cctomato03/sdwan-controller/internal/service"
	"github.com/cctomato03/sdwan-controller/pkg/cache"
	"github.com/cctomato03/sdwan-controller/pkg/captcha"
	"github.com/cctomato03/sdwan-controller/pkg/id"
	"github.com/cctomato03/sdwan-controller/pkg/jwt"
	"github.com/cctomato03/sdwan-controller/pkg/storage"
)

// sdwanSyncInterval 跨控制器同步守护周期（指标 7/36）。
// 与 controller_peer.last_version（最近更新毫秒）配合，实现「策略/拓扑变更
// ≤ 同步周期自动补齐」的增量同步。
const sdwanSyncInterval = 10 * time.Second

// App 运行中的应用实例。
type App struct {
	Cfg     *config.Config
	Svc     *service.Service
	Engine  *gin.Engine
	server  *http.Server
	mtls    *http.Server
	closeFn []func()
}

// Run 启动应用，ctx 取消时优雅关停。
func Run(ctx context.Context, configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if err := logger.Init(cfg.Log); err != nil {
		return fmt.Errorf("初始化日志失败: %w", err)
	}
	defer logger.Sync()

	logger.S().Infow("starting", "app", cfg.App.Name, "env", cfg.App.Env, "port", cfg.App.Port)

	// 雪花 ID
	if err := id.Init(1); err != nil {
		return fmt.Errorf("初始化 ID 生成器失败: %w", err)
	}

	// 数据库：mysql（生产默认）| sqlite（单机开箱即用）
	db, err := database.Open(cfg.MySQL)
	if err != nil {
		return err
	}
	if cfg.MySQL.AutoMigrate {
		if cfg.MySQL.Driver == "sqlite" {
			if err = migrate.RunSQLite(db); err == nil {
				err = migrate.RunSQLiteSeed(db)
			}
		} else {
			err = migrate.Run(db)
		}
		if err != nil {
			return fmt.Errorf("数据库迁移失败: %w", err)
		}
		logger.S().Info("数据库迁移完成")
	}

	// Redis：未启用或不可用且允许降级时，使用进程内缓存/验证码存储。
	var rdb *redis.Client
	if cfg.Redis.Enabled {
		rdb, err = database.OpenRedis(cfg.Redis)
		if err != nil {
			if !cfg.Redis.Optional {
				return err
			}
			logger.S().Warnw("Redis 不可用，降级为进程内缓存（仅适用于单实例）", "err", err)
			rdb = nil
		}
	}
	c := cache.New(rdb, cfg.Redis.Prefix)

	// 存储
	st, err := storage.New(cfg.Storage)
	if err != nil {
		return fmt.Errorf("初始化文件存储失败: %w", err)
	}

	// 基础设施服务
	jwtMgr := jwt.New(cfg.JWT.Secret, cfg.JWT.SecretPrev, cfg.JWT.AccessTTL, cfg.JWT.RefreshTTL, cfg.JWT.Issuer)
	var captchaStore base64Captcha.Store
	if rdb != nil {
		captchaStore = captcha.NewRedisStore(rdb, cfg.Redis.Prefix, 2*time.Minute)
	} else {
		captchaStore = captcha.NewMemoryStore(2 * time.Minute)
	}
	captchaSvc := captcha.NewService(captchaStore, cfg.Auth.CaptchaEnabled)

	repo := repository.New(db, c, cfg)

	// SDWAN 运行时单例：仅在启用时构造；未启用时保持 nil，控制器仍可正常启动。
	var keyring *pki.Keyring
	var ipamMgr *ipam.Manager
	var policyEng *policy.Engine
	if cfg.SDWAN.Enabled {
		keyring, err = pki.NewKeyringWithAlgorithm(cfg.SDWAN.PKISecret, cfg.SDWAN.CryptoAlgorithm)
		if err != nil {
			return fmt.Errorf("初始化 SDWAN PKI 密钥环失败: %w", err)
		}
		ipamMgr = ipam.New(db)
		policyEng = policy.New(db, policy.WithObserver(sdwanPolicyObserver{}))
		if err := policyEng.Start(ctx, 0); err != nil {
			return fmt.Errorf("初始化 SDWAN 策略引擎失败: %w", err)
		}
	}

	svc := service.New(&service.Deps{
		Repo:       repo,
		Cache:      c,
		Cfg:        cfg,
		JWT:        jwtMgr,
		Captcha:    captchaSvc,
		Storage:    st,
		PKIKeyring: keyring,
		IPAM:       ipamMgr,
		Policy:     policyEng,
	})

	// 初始化基础数据（默认租户/根部门/内置角色）与超管账号
	if err := ensureBaseData(ctx, cfg, repo); err != nil {
		return fmt.Errorf("初始化基础数据失败: %w", err)
	}
	if err := ensureAdmin(ctx, cfg, repo, svc); err != nil {
		return fmt.Errorf("初始化管理员失败: %w", err)
	}

	h := api.New(svc)
	engine := router.New(cfg, svc, h)

	// 定时任务调度器
	svc.RegisterJobHandlers()
	// SDWAN 启用时幂等确保会话维护任务存在：SQLite 模式不执行 seed SQL，
	// 只能在这里补齐；写入失败仅告警，不阻断控制器启动。
	if cfg.SDWAN.Enabled {
		if err := svc.EnsureSDWANMaintenanceJob(ctx); err != nil {
			logger.S().Errorw("确保 SDWAN 会话维护任务失败", "err", err)
		}
		// 到期授权自动回收任务（指标 31/47）：与会话维护解耦，独立 cron 与观测。
		if err := svc.EnsureSDWANGrantReclaimJob(ctx); err != nil {
			logger.S().Errorw("确保 SDWAN 授权回收任务失败", "err", err)
		}
	}
	sch := scheduler.New(svc)
	if cfg.Scheduler.Enabled {
		sch.Start(ctx)
		defer sch.Stop()
		h.ReloadJobs = sch.Reload
	}

	// 多级控制器同步守护（指标 7/36）：周期把本地策略/拓扑/状态快照推送到
	// 已启用的 controller_peer。best-effort：对等体不可达只记日志，本地控制面
	// 运行不受影响；对等体恢复后下一轮自动补齐（last_version 落后即推送）。
	//
	// 守护是否启动：SDWAN 启用且配置了同步对等体地址（sync_peers 里的 URL 会被
	// 记录为 controller_peer）或设置了 region_id。
	if cfg.SDWAN.Enabled {
		if cfg.SDWAN.Controller.HA.Enabled {
			go runSDWANHALeader(ctx, svc, cfg)
		}
		tenantID := cfg.Tenant.DefaultID
		if tenantID == 0 {
			tenantID = 1
		}
		go svc.RunSDWANControllerSync(ctx, tenantID, sdwanSyncInterval)
		logger.S().Info("SDWAN 跨控制器同步守护已启动",
			"tenantId", tenantID, "regionId", cfg.SDWAN.RegionID,
			"interval", sdwanSyncInterval.String())
		defer logger.S().Info("SDWAN 跨控制器同步守护已退出")
	}

	app := &App{Cfg: cfg, Svc: svc, Engine: engine}
	app.server = &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.App.Port),
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.S().Infof("HTTP 服务已启动: http://localhost:%d", cfg.App.Port)
		if err := app.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	// 管理通道 mTLS（指标 12）：独立 HTTPS 端口，要求客户端证书（节点 mgmt 证书）。
	// HTTP 入口继续保留：便于入网/引导与不支持 mTLS 的旧 Agent 平滑升级。
	if cfg.SDWAN.Enabled && cfg.SDWAN.Controller.MTLS.Enabled {
		material, merr := buildControllerMTLS(ctx, repo, cfg)
		if merr != nil {
			return fmt.Errorf("初始化管理通道 mTLS 失败: %w", merr)
		}
		app.mtls = &http.Server{
			Addr:              cfg.SDWAN.Controller.MTLS.Listen,
			Handler:           engine,
			TLSConfig:         material.config,
			ReadHeaderTimeout: 10 * time.Second,
		}
		go func() {
			logger.S().Infof("管理通道 mTLS 已启动: https://%s（要求客户端证书）", cfg.SDWAN.Controller.MTLS.Listen)
			if err := app.mtls.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.S().Errorw("管理通道 mTLS 异常退出", "err", err)
			}
		}()
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.S().Info("收到退出信号，开始优雅关停")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := app.server.Shutdown(shutdownCtx); err != nil {
		logger.S().Errorw("HTTP 服务关停异常", "err", err)
	}
	if app.mtls != nil {
		if err := app.mtls.Shutdown(shutdownCtx); err != nil {
			logger.S().Errorw("管理通道 mTLS 关停异常", "err", err)
		}
	}
	if sqlDB, err := db.DB(); err == nil {
		_ = sqlDB.Close()
	}
	if rdb != nil {
		_ = rdb.Close()
	}

	logger.S().Info("已退出")
	return nil
}
