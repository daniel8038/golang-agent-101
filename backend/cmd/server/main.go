package main

import (
	"context"
	"fmt"
	"os"

	"github.com/daniel8038/golang-agent-101/internal/config"
	"github.com/daniel8038/golang-agent-101/internal/infra"
	"github.com/daniel8038/golang-agent-101/internal/observability/logger"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "server exited: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	// ===== ① 配置与日志 =====
	cfg, err := config.Load("")
	if err != nil {
		return err
	}
	logger.Init(cfg.Log.Level, cfg.Log.Format)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// ===== ③ 基础设施 =====
	db, err := infra.NewPG(ctx, &cfg.PG)
	if err != nil {
		return fmt.Errorf("pg: %w", err)
	}
	rdb, err := infra.NewRedis(ctx, &cfg.Redis)
	if err != nil {
		return fmt.Errorf("redis: %w", err)
	}

	// ===== ④ 服务 =====
	return nil
}
