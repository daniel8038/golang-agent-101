// Package config 负责在进程启动时加载配置。
//
// 配置来源有三层，后者覆盖前者：
//  1. configs/config.yaml                 默认配置，本地开发主要改这个文件
//  2. configs/config.{env}.yaml           按环境叠加的可选文件，例如 config.prod.yaml
//  3. 环境变量                             部署时用来覆盖端口、密钥等，不必改仓库里的 yaml
//
// 加载完成后，其它包只依赖这里的 Config 结构体，不再自己读 yaml。
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config 是整份配置在内存中的样子。
// 字段必须和 configs/config.yaml 的层级对应，否则 Unmarshal 填不进去。
// `mapstructure:"http"` 表示：yaml 里的 http: 这一段，映射到 Config.HTTP。
type Config struct {
	Env   string `mapstructure:"env"`   // 运行环境，例如 dev / prod。Load 里会再用环境变量覆盖一次
	HTTP  HTTP   `mapstructure:"http"`  // HTTP 服务监听与关停
	Log   Log    `mapstructure:"log"`   // 日志级别和输出格式
	PG    PG     `mapstructure:"pg"`    // PostgreSQL 连接与连接池
	Redis Redis  `mapstructure:"redis"` // Redis 地址与连接池
	JWT   JWT    `mapstructure:"jwt"`   // 登录令牌的密钥和有效期
}

// HTTP 对应 yaml 的 http: 段。服务启动、优雅关停会读这些值。
type HTTP struct {
	Port            string        `mapstructure:"port"`             // 监听端口，写成字符串是为了兼容 "8080" 这种配置
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"` // 收到退出信号后，最多再等多久让进行中的请求结束
}

// Log 对应 yaml 的 log: 段。当前结构体只接了 level / format。
// yaml 里多出来的 time_format、file_name 等字段，Unmarshal 时会被忽略，不会报错。
type Log struct {
	Level  string `mapstructure:"level"`  // debug / info / warn / error
	Format string `mapstructure:"format"` // json 适合机器采集；console 适合本地肉眼看
}

// PG 对应 yaml 的 pg: 段。infra 初始化 PostgreSQL 时会用到。
type PG struct {
	DSN             string        `mapstructure:"dsn"`               // 连接串：用户、密码、地址、库名都在这一串里
	MaxOpenConns    int           `mapstructure:"max_open_conns"`    // 连接池最多同时打开多少条数据库连接
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`    // 空闲时最多保留多少条连接，供下次复用
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"` // 单条连接最长存活时间，到期后换新连接
}

// Redis 对应 yaml 的 redis: 段。缓存、会话、限流等会用到。
type Redis struct {
	Addr     string `mapstructure:"addr"`      // Redis 地址，例如 localhost:6379
	Password string `mapstructure:"password"`  // 无密码时 yaml 里可以留空
	DB       int    `mapstructure:"db"`        // Redis 逻辑库编号，默认 0
	PoolSize int    `mapstructure:"pool_size"` // 客户端连接池大小
}

// JWT 对应 yaml 的 jwt: 段。签发和校验登录令牌时使用。
type JWT struct {
	Secret     string        `mapstructure:"secret"`      // 签名密钥。生产环境必须足够长，且不能用示例值
	AccessTTL  time.Duration `mapstructure:"access_ttl"`  // 访问令牌有效期，短一些更安全
	RefreshTTL time.Duration `mapstructure:"refresh_ttl"` // 刷新令牌有效期，用来换新的访问令牌
}

// Load 读取配置并返回填好的 Config。
//
// configDir 是配置目录。传空字符串时，会按下面顺序寻找：
//  1. 当前工作目录下的 configs/     适合在 backend/ 里 go run
//  2. 可执行文件旁边的 configs/     适合编译后把二进制和 configs 放一起
//
// 返回的 error 表示启动失败：配置文件读不到、yaml 格式不对、生产密钥不合格，都应阻止进程继续跑。
func Load(configDir string) (*Config, error) {
	if configDir == "" {
		// 调用方没指定目录时，自动探测 configs/ 在哪。
		// 先看工作目录，再看可执行文件所在目录，覆盖“本地开发”和“部署运行”两种启动方式。
		for _, dir := range []string{"configs", filepath.Join(exeDir(), "configs")} {
			if isDir(dir) {
				configDir = dir
				break
			}
		}
		if configDir == "" {
			// 两个候选目录都不存在时，仍落到 "configs"。
			// 后面 ReadInConfig 会失败并返回明确错误，避免静默用空配置启动。
			configDir = "configs"
		}
	}

	// 用环境变量决定当前是哪套环境。未设置时按开发环境处理。
	env := os.Getenv("MY_AGENT_ENV")
	if env == "" {
		env = "dev"
	}

	// 每个 Load 使用独立的 Viper 实例，避免全局 Viper 被别处改掉。
	v := viper.New()
	v.SetConfigName("config")  // 文件名，不含后缀。这里对应 config.yaml
	v.SetConfigType("yaml")    // 告诉 Viper 按 YAML 解析
	v.AddConfigPath(configDir) // 只在这个目录里找配置文件
	if err := v.ReadInConfig(); err != nil {
		// 默认配置是必需的。读失败说明目录不对、文件缺失或 yaml 语法错误。
		return nil, fmt.Errorf("read config.yaml: %w", err)
	}

	// 再尝试叠加 config.dev.yaml / config.prod.yaml。
	// 这样可以把“所有环境共用的默认值”和“某个环境的差异”拆开。
	v.SetConfigName("config." + env)
	if err := v.MergeInConfig(); err != nil {
		// 环境专属文件是可选的：没有这个文件很正常，直接忽略。
		// 如果文件存在但内容坏了，必须把错误返回，避免带着半份配置启动。
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, fmt.Errorf("merge config.%s.yaml: %w", env, err)
		}
	}

	// 让环境变量可以覆盖 yaml。
	// SetEnvPrefix("MY_AGENT") 表示只认 MY_AGENT_ 开头的变量。
	// SetEnvKeyReplacer 把配置键里的点换成下划线：http.port -> http_port。
	// 两者合起来，http.port 对应的环境变量名是 MY_AGENT_HTTP_PORT。
	v.SetEnvPrefix("MY_AGENT")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// Viper 从环境变量读到的值都是字符串。
	// 对 duration、部分嵌套字段，AutomaticEnv 不一定能在 Unmarshal 时完成类型转换。
	// 这里对端口做一次手动兜底：只要 NX_HTTP__PORT 有值，就强行写进 http.port。
	// 注意：当前读取的变量名仍是课程项目的 NX_HTTP__PORT，和上面的 MY_AGENT 前缀还没有对齐。
	if s := os.Getenv("MY_AGENT_HTTP_PORT"); s != "" {
		v.Set("http.port", s)
	}

	// 把 Viper 里合并后的键值，填进 Config 结构体。
	// 字段靠 mapstructure 标签对齐 yaml 键名；对不上的字段会保持零值。
	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}

	// 最终环境以 MY_AGENT_ENV 为准，避免 yaml 里的 env 和环境变量打架。
	cfg.Env = env
	if err := validate(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// validate 检查“带着这份配置启动是否安全”。
// 开发环境直接通过，方便使用示例密钥。
// 生产环境要求 JWT 密钥足够长，并且不能继续用占位字符串。
func validate(cfg *Config) error {
	if cfg.Env != "prod" && cfg.Env != "production" {
		return nil
	}
	if len(cfg.JWT.Secret) < 32 || cfg.JWT.Secret == "change-me-in-prod" {
		// 错误文案里的 NX_JWT__SECRET 也是从课程项目带过来的名字。
		// 当前 jwt.secret 若要用环境变量覆盖，需要和上面的前缀规则保持一致后再改这句提示。
		return fmt.Errorf("production requires NX_JWT__SECRET to be a unique secret of at least 32 characters")
	}
	return nil
}

// isDir 判断路径存在并且是目录。
// Load 用它探测 configs/，避免把普通文件误当成配置目录。
func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// exeDir 返回当前可执行文件所在目录。
// 部署时常见布局是：
//
//	/opt/my-agent/server
//	/opt/my-agent/configs/config.yaml
//
// 这时工作目录不一定是 /opt/my-agent，所以还要能从二进制位置反推 configs/。
func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		// 拿不到可执行文件路径时退回当前目录，让后续探测继续进行。
		return "."
	}
	return filepath.Dir(exe)
}
