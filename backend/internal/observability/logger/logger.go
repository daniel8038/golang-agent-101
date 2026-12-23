// Package logger 提供进程内共用的结构化日志。
//
// 用法（必须先 Init，再打日志）：
//
//	cfg, err := config.Load("configs")
//	logger.Init(cfg.Log.Level, cfg.Log.Format)
//
//	logger.Info("server started", zap.String("port", cfg.HTTP.Port))
//	logger.Error("query failed", zap.Error(err), logger.TraceID(traceID))
//
//	// 需要完整 zap API 时：
//	logger.L().Sugar().Infof("user %d login", userID)
//
// Init 之前如果调用 L()/Info()，会落到空 logger，日志被丢弃，进程不会 panic。
// 所以 main 里应先加载配置，再立刻 Init，然后才去连数据库、起 HTTP。
package logger

import (
	"os"
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// lg 是全局 logger。业务代码不要直接碰它，统一走 Init / L / Info 这些函数。
var lg *zap.Logger

// Init 按配置创建全局 logger，整个进程只应在启动时调用一次。
//
// 参数来自 configs/config.yaml 的 log 段：
//
//	logger.Init(cfg.Log.Level, cfg.Log.Format)
//
// level 决定最低输出级别：
//   - debug：开发排查，日志最多
//   - info：默认，记录正常运行信息
//   - warn：只保留警告和错误
//   - error：只保留错误
//
// format 决定长什么样：
//   - json：一行一条 JSON，适合采集和检索
//   - console：对人友好的文本，适合本地看终端
//
// 未知 level 会落到 info；format 不是 console 时一律按 json 输出。
func Init(level, format string) {
	// 先给一个安全默认值，避免配置写错时完全没日志级别。
	lvl := zapcore.InfoLevel
	switch strings.ToLower(level) {
	case "debug":
		lvl = zapcore.DebugLevel
	case "warn":
		lvl = zapcore.WarnLevel
	case "error":
		lvl = zapcore.ErrorLevel
	}

	// EncoderConfig 决定字段名和时间格式。
	// 生产默认字段比较“机器友好”；这里把时间键改成 ts，时间改成 ISO8601，方便对照。
	encCfg := zap.NewProductionEncoderConfig()
	encCfg.TimeKey = "ts"
	encCfg.EncodeTime = zapcore.ISO8601TimeEncoder

	var enc zapcore.Encoder
	if strings.EqualFold(format, "console") {
		enc = zapcore.NewConsoleEncoder(encCfg)
	} else {
		enc = zapcore.NewJSONEncoder(encCfg)
	}

	// Core = 编码器 + 输出位置 + 级别。
	// 日志统一打到 stdout。容器环境里由 Docker / 采集器收走，应用自己不必写文件。
	// Lock 保证多 goroutine 同时打日志时不会把一行内容写乱。
	core := zapcore.NewCore(enc, zapcore.Lock(os.Stdout), lvl)

	// AddCallerSkip(1)：因为外面通常调用的是 logger.Info，而不是直接 lg.Info。
	// 跳过一层后，日志里的 caller 会指向真正的业务代码位置。
	// Error 级别额外打堆栈，方便查崩溃原因。
	lg = zap.New(core, zap.AddCallerSkip(1), zap.AddStacktrace(zapcore.ErrorLevel))
}

// L 返回全局 *zap.Logger。
//
// 用法：
//
//	logger.L().Info("postgres connected", logger.TraceID("infra"))
//	logger.L().Sugar().Warnf("redis ping failed: %v", err)
//
// 日常业务优先用下面的 Info/Error 便捷函数。
// 只有需要 Sugar、With、Named 这类完整 zap 能力时，才直接拿 L()。
//
// 若还没调用 Init，这里返回 Nop logger：调用不会 panic，但什么都不输出。
func L() *zap.Logger {
	if lg == nil {
		return zap.NewNop()
	}
	return lg
}

// 下面四个是最常用的写法，内部都转给全局 logger。
//
//	logger.Debug("cache miss", zap.String("key", key))
//	logger.Info("request done", zap.Int("status", 200))
//	logger.Warn("retrying", zap.Int("attempt", 2))
//	logger.Error("save failed", zap.Error(err))
//
// fields 用来附加结构化字段，不要把变量拼进 msg 字符串里。
func Debug(msg string, fields ...zap.Field) { L().Debug(msg, fields...) }
func Info(msg string, fields ...zap.Field)  { L().Info(msg, fields...) }
func Warn(msg string, fields ...zap.Field)  { L().Warn(msg, fields...) }
func Error(msg string, fields ...zap.Field) { L().Error(msg, fields...) }

// TraceID 构造一个 trace_id 字段，用来把同一次请求的日志串起来。
//
//	logger.Info("chat start", logger.TraceID(traceID), zap.Int64("user_id", uid))
func TraceID(id string) zap.Field { return zap.String("trace_id", id) }
