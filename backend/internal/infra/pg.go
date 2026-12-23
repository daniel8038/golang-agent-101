// Package infra 负责启动时连接外部基础设施。
// PostgreSQL 的连接创建、连接池、探活都放在这里；业务查询不写在本包。
package infra

import (
	"context"
	"fmt"
	"time"

	"github.com/daniel8038/golang-agent-101/internal/config"
	"github.com/daniel8038/golang-agent-101/internal/observability/logger"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// NewPG 创建并返回一个可用的 GORM 数据库句柄。
//
// 用法（在 main / 启动装配处调用一次，然后把 db 传给 repo）：
//
//	cfg, err := config.Load("configs")
//	logger.Init(cfg.Log.Level, cfg.Log.Format) // 先初始化日志，GORM 日志会转发到这里
//
//	db, err := infra.NewPG(ctx, &cfg.PG)
//	if err != nil {
//	    return err
//	}
//	// 之后：
//	//   repo.New(db)
//	//   db.WithContext(ctx).First(&user, id)
//
// 返回的 *gorm.DB 内部自带连接池，整个进程复用这一份即可，不要每个请求都 NewPG。
// 失败时返回 error，调用方应停止启动：DSN 为空、连不上、Ping 超时，都不该带着坏连接继续跑。
func NewPG(ctx context.Context, cfg *config.PG) (*gorm.DB, error) {
	// GORM 自己的 SQL 日志级别。Warn 表示主要打慢查询和错误，避免开发时每条 SQL 刷屏。
	logLevel := gormlogger.Warn

	// DSN 来自 configs/config.yaml 的 pg.dsn。空字符串说明配置没加载成功或字段没对上。
	if cfg.DSN == "" {
		return nil, fmt.Errorf("pg dsn is empty")
	}

	// postgres.Open(cfg.DSN) 只是告诉 GORM 用 Postgres 驱动，以及连哪台库。
	// gorm.Open 才会真正建立连接池，并返回后续查询要用的 *gorm.DB。
	db, err := gorm.Open(postgres.Open(cfg.DSN), &gorm.Config{
		// 表结构交给 migrations 管理。这里关掉 GORM 自动迁移时创建外键，
		// 避免和手写 SQL 迁移抢着改表。当前 NewPG 本身也不会 AutoMigrate。
		DisableForeignKeyConstraintWhenMigrating: true,
		Logger: gormlogger.New(
			gormWriter{}, // GORM 打出来的日志不直接进终端，转交给 zap
			gormlogger.Config{
				SlowThreshold:             200 * time.Millisecond, // 超过 200ms 的 SQL 记为慢查询
				LogLevel:                  logLevel,
				IgnoreRecordNotFoundError: true, // First 找不到记录时不打 error，业务里自己判断
			},
		),
	})
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}

	// *gorm.DB 底下是 database/sql 的 *sql.DB。连接池参数要设在这一层。
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get sql.DB: %w", err)
	}

	// 这三项对应 yaml 的 pg.max_open_conns / max_idle_conns / conn_max_lifetime。
	// 不设的话会用 database/sql 默认值，高并发时更容易把数据库连接打满。
	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	// 启动时立刻 Ping：把“数据库没起来 / 密码错了”暴露在启动阶段。
	// 单独给 5 秒超时，避免 Postgres 没响应时启动流程一直卡住。
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(pingCtx); err != nil {
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return db, nil
}

// gormWriter 实现 GORM 需要的 Printf 接口。
// GORM 产生日志时会调用 Printf，这里再转成 zap 的 Info，保证全项目日志出口一致。
//
// 用法：业务代码不用手动创建它。NewPG 里已经把 gormWriter{} 交给 GORM。
// 前提是 logger.Init 已经执行过，否则 L() 是空 logger，GORM 日志会被丢掉。
type gormWriter struct{}

func (gormWriter) Printf(format string, args ...any) {
	logger.L().Sugar().Infof("[gorm] "+format, args...)
}
