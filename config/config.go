// Package config resolves immutable startup configuration. Runtime settings are
// owned by their business modules and are not loaded here.
package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config is a resolved startup snapshot. Constructors copy the fields they need.
// RuntimeID remains a migration-time application identity, assigned by the owner.
type Config struct {
	RuntimeID               string
	FilePath                string
	BaseDir                 string
	DataDir                 string
	SkillDir                string
	ListenAddr              string
	ProxyAddr               string
	Database                Database
	DatabaseSource          string
	SQLite                  SQLite
	SideRequestOutputTokens int
}

// Database holds the resolved connection value; connections and pools live in db.
type Database struct{ DSN string }

// SQLite holds the resolved path to the local traffic index.
type SQLite struct{ Path string }

// Options contains explicit command-line overrides. Nil selects the existing
// default; a pointer to an empty string preserves an explicitly empty flag.
type Options struct {
	DataDir    *string
	ListenAddr *string
	ProxyAddr  *string
}

type fileConfig struct {
	Database databaseFields `json:"database"`
	SkillDir string         `json:"skill_dir"`
}

type databaseFields struct {
	DSN      string `json:"dsn"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	DBName   string `json:"dbname"`
	SSLMode  string `json:"sslmode"`
}

// LoadConfig reads startup inputs once and resolves their precedence and paths.
// It does not create directories, connect to a database, or start background work.
// As before, an unreadable/malformed file may fall back to environment settings;
// missing database configuration is an error, never a built-in database default.
func LoadConfig(opts Options) (Config, error) {
	base, err := filepath.Abs(baseDir())
	if err != nil {
		return Config{}, fmt.Errorf("resolve base directory: %w", err)
	}
	path, err := configPath(base)
	if err != nil {
		return Config{}, err
	}
	var file fileConfig
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &file)
	}
	cfg := Config{FilePath: path, BaseDir: base, ListenAddr: ":8787", ProxyAddr: "127.0.0.1:8788"}
	if n, err := strconv.Atoi(os.Getenv("ARTEX_BTW_MAX_OUTPUT_TOKENS")); err == nil && n >= 256 && n <= 32768 {
		cfg.SideRequestOutputTokens = n
	}
	if opts.ListenAddr != nil {
		cfg.ListenAddr = *opts.ListenAddr
	}
	if opts.ProxyAddr != nil {
		cfg.ProxyAddr = *opts.ProxyAddr
	}
	dataDir := filepath.Join(base, "data")
	if opts.DataDir != nil {
		dataDir = *opts.DataDir
	}
	cfg.DataDir, err = filepath.Abs(dataDir)
	if err != nil {
		return Config{}, fmt.Errorf("resolve data directory: %w", err)
	}
	cfg.SQLite.Path = filepath.Join(cfg.DataDir, "traffic", "_index", "index.sqlite")
	skillDir := strings.TrimSpace(os.Getenv("ARTEX_SKILL_DIR"))
	if skillDir == "" {
		skillDir = strings.TrimSpace(file.SkillDir)
	}
	if skillDir == "" {
		skillDir = filepath.Join(base, "skills")
	}
	cfg.SkillDir, err = filepath.Abs(skillDir)
	if err != nil {
		return Config{}, fmt.Errorf("resolve skill directory: %w", err)
	}
	envDSN := strings.TrimSpace(os.Getenv("ARTEX_PG_DSN"))
	switch {
	case envDSN != "":
		cfg.Database.DSN = envDSN
		cfg.DatabaseSource = "环境变量 ARTEX_PG_DSN"
	case strings.TrimSpace(file.Database.DSN) != "":
		cfg.Database.DSN = strings.TrimSpace(file.Database.DSN)
		cfg.DatabaseSource = "配置文件 " + path + " (database.dsn)"
	case file.Database.Host != "" || file.Database.DBName != "" || file.Database.User != "":
		cfg.Database.DSN = file.Database.buildDSN()
		cfg.DatabaseSource = "配置文件 " + path + " (database 字段)"
	default:
		return Config{}, fmt.Errorf("未找到数据库配置：环境变量 ARTEX_PG_DSN 未设置，且配置文件 %s 未提供 database（dsn 或 host/user/dbname）。请创建该配置文件或设置环境变量后重试", path)
	}
	return cfg, nil
}

// configPath retains explicit environment, working-directory, executable-directory
// precedence, and fixes the selected path for runtime file readers.
func configPath(base string) (string, error) {
	if value := strings.TrimSpace(os.Getenv("ARTEX_CONFIG")); value != "" {
		return filepath.Abs(value)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve config directory: %w", err)
	}
	candidates := []string{filepath.Join(cwd, "config.json"), filepath.Join(base, "config.json")}
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return candidates[0], nil
}

func baseDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	dir := filepath.Dir(exe)
	if isGoRunDir(dir) {
		return "." // throwaway `go run` binary → use CWD
	}
	return dir
}

// isGoRunDir reports whether dir is where `go run` parked its executable: under
// the system temp dir (cache miss), or anywhere inside a Go build cache
// (…/go-build/…, the cache-hit case — NOT under os.TempDir(), which is why the
// old temp-only check failed intermittently). In both cases the binary is
// throwaway, so config/data must resolve against the CWD.
func isGoRunDir(dir string) bool {
	if tmp := os.TempDir(); tmp != "" {
		if rel, err := filepath.Rel(tmp, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
		if seg == "go-build" {
			return true
		}
	}
	return false
}

func (d databaseFields) buildDSN() string {
	host := d.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := d.Port
	if port == 0 {
		port = 5432
	}
	ssl := d.SSLMode
	if ssl == "" {
		ssl = "disable"
	}
	u := url.URL{
		Scheme: "postgres",
		Host:   host + ":" + strconv.Itoa(port),
		Path:   "/" + d.DBName,
	}
	if d.User != "" {
		if d.Password != "" {
			u.User = url.UserPassword(d.User, d.Password)
		} else {
			u.User = url.User(d.User)
		}
	}
	u.RawQuery = url.Values{"sslmode": {ssl}}.Encode()
	return u.String()
}
