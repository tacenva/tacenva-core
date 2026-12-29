package config

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/oklog/ulid/v2"
)

const (
	ConfigDirName  = "Tacenva"
	ConfigFileName = "config.toml"

	AppDBFileName    = "tacenva.db"
	backupDBFileName = "backup.db"
	nodeDirName      = "node"

	DefaultPort = 49153
)

type Config struct {
	BaseDir string `toml:"-"`

	SotID  string       `toml:"sot_id"`
	Server ServerConfig `toml:"server"`
	TLS    TLSConfig    `toml:"tls"`
}

type ServerConfig struct {
	Port     int    `toml:"port"`
	Hostname string `toml:"hostname"`
}

type TLSConfig struct {
	CertFile string `toml:"cert_file"`
	KeyFile  string `toml:"key_file"`
}

func Default() (*Config, error) {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown"
	}

	return &Config{
		Server: ServerConfig{
			Port:     DefaultPort,
			Hostname: strings.ToLower(strings.TrimSpace(hostname)),
		},
		TLS: TLSConfig{
			CertFile: filepath.Join("certs", "server.crt"),
			KeyFile:  filepath.Join("certs", "server.key"),
		},
	}, nil
}

func (cfg *Config) Identity() string {
	username := "unknown"

	currentUser, err := user.Current()
	if err == nil {
		username = strings.TrimSpace(currentUser.Username)

		if index := strings.LastIndex(username, `\`); index >= 0 {
			username = username[index+1:]
		}

		if username == "" {
			username = "unknown"
		}
	}

	hostname := strings.TrimSpace(cfg.Server.Hostname)
	if hostname == "" {
		hostname = "unknown"
	}

	return strings.ToLower(username + "@" + hostname)
}

func (cfg *Config) path(parts ...string) string {
	return filepath.Join(
		append([]string{cfg.BaseDir}, parts...)...,
	)
}

func (cfg *Config) TLSCertPath() string {
	if filepath.IsAbs(cfg.TLS.CertFile) {
		return cfg.TLS.CertFile
	}

	return cfg.path(cfg.TLS.CertFile)
}

func (cfg *Config) TLSKeyPath() string {
	if filepath.IsAbs(cfg.TLS.KeyFile) {
		return cfg.TLS.KeyFile
	}

	return cfg.path(cfg.TLS.KeyFile)
}

func (cfg *Config) NodeDir(sotID string) string {
	return cfg.path(
		nodeDirName,
		sotID,
	)
}

func (cfg *Config) BackupDir() string {
	return cfg.path(
		"backups",
	)
}

func (cfg *Config) BackupPath(
	checkpointName string,
) string {
	return cfg.path(
		"backups",
		checkpointName+".tar.gz",
	)
}

func (cfg *Config) VaultDir(sotID *string) string {
	if sotID == nil {
		sotID = &cfg.SotID
	}

	return cfg.path(
		nodeDirName,
		*sotID,
		"vault",
	)
}

func (cfg *Config) ServiceDir(sotID *string) string {
	if sotID == nil {
		sotID = &cfg.SotID
	}

	return cfg.path(
		nodeDirName,
		*sotID,
		"service",
	)
}

func (cfg *Config) EnvironmentDir(sotID *string, serviceID string) string {
	if sotID == nil {
		sotID = &cfg.SotID
	}

	return cfg.path(
		nodeDirName,
		*sotID,
		"service",
		serviceID,
	)
}

func (cfg *Config) BackupDBFilepath() string {
	return cfg.path(backupDBFileName)
}

func (cfg *Config) AppDBFilepath() string {
	return cfg.path(AppDBFileName)
}

func (cfg *Config) setSotID(sotID string) error {
	if sotID == "" {
		return fmt.Errorf("sot ulid is required")
	}

	cfg.SotID = sotID

	if err := cfg.Save(); err != nil {
		return fmt.Errorf("save sot ulid: %w", err)
	}

	return nil
}

func (cfg *Config) Save() error {
	if cfg.BaseDir == "" {
		return fmt.Errorf("config base directory is required")
	}

	if err := os.MkdirAll(cfg.BaseDir, 0700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}

	configPath := cfg.path(ConfigFileName)

	if err := atomicWrite(configPath, data, 0600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}

	return nil
}

func Load(dev bool) (*Config, error) {
	baseDir, err := getBaseDir(dev)
	if err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return nil, fmt.Errorf("open config directory: %w", err)
	}
	defer root.Close()

	data, err := root.ReadFile(ConfigFileName)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	cfg, err := Default()
	if err != nil {
		return nil, err
	}

	if _, err := toml.Decode(string(data), cfg); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}

	cfg.BaseDir = baseDir

	return cfg, nil
}

func LoadOrCreate(dev bool) (*Config, error) {
	baseDir, err := getBaseDir(dev)
	if err != nil {
		return nil, err
	}

	configPath := filepath.Join(baseDir, ConfigFileName)

	if _, err := os.Stat(configPath); err == nil {
		cfg, err := Load(dev)
		if err != nil {
			return nil, err
		}

		if cfg.SotID == "" {
			if err := cfg.setSotID(ulid.Make().String()); err != nil {
				return nil, err
			}
		}

		return cfg, nil
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("check config: %w", err)
	}

	cfg, err := Default()
	if err != nil {
		return nil, err
	}

	cfg.BaseDir = baseDir

	if err := cfg.setSotID(ulid.Make().String()); err != nil {
		return nil, err
	}

	return cfg, nil
}

func getBaseDir(dev bool) (string, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("get config directory: %w", err)
	}

	dirName := ConfigDirName

	if dev {
		dirName += "-dev"
	}

	return filepath.Join(configDir, dirName), nil
}
