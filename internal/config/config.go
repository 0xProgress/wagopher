// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	DataDir            string `yaml:"data_dir"`
	Host               string `yaml:"host"`
	Port               int    `yaml:"port"`
	Debug              bool   `yaml:"debug"`
	LogLevel           string `yaml:"log_level"`
	DefaultCountryCode string `yaml:"default_country_code"`
	SetupToken         string `yaml:"-"`
	PairPhone          string `yaml:"-"`
	ConfigFile         string `yaml:"-"`
	Version            bool   `yaml:"-"`
	DevFake            bool   `yaml:"-"`
}

func Defaults() Config {
	return Config{
		DataDir:  "./data",
		Host:     "127.0.0.1",
		Port:     8080,
		LogLevel: "warn",
	}
}

func Load(args []string) (Config, error) {
	cfg := Defaults()
	path := configPath(args)
	if path != "" {
		if err := loadYAML(path, &cfg); err != nil {
			return Config{}, err
		}
		cfg.ConfigFile = path
	}
	if err := applyEnvironment(&cfg); err != nil {
		return Config{}, err
	}
	if err := applyFlags(args, path, &cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func configPath(args []string) string {
	path := os.Getenv("WAGOPHER_CONFIG")
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--config" && i+1 < len(args):
			path = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--config="):
			path = strings.TrimPrefix(args[i], "--config=")
		}
	}
	return path
}

func loadYAML(path string, cfg *Config) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open config file: %w", err)
	}
	defer file.Close()

	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil {
		return fmt.Errorf("decode config file: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("config file must contain one YAML document")
		}
		return fmt.Errorf("decode config file: %w", err)
	}
	return nil
}

func applyEnvironment(cfg *Config) error {
	for key, target := range map[string]*string{
		"WAGOPHER_DATA":                 &cfg.DataDir,
		"WAGOPHER_HOST":                 &cfg.Host,
		"WAGOPHER_DEFAULT_COUNTRY_CODE": &cfg.DefaultCountryCode,
		"WAGOPHER_PAIR_PHONE":           &cfg.PairPhone,
		"WAGOPHER_SETUP_TOKEN":          &cfg.SetupToken,
		"SETUP_TOKEN":                   &cfg.SetupToken,
		"LOG_LEVEL":                     &cfg.LogLevel,
	} {
		if value, ok := os.LookupEnv(key); ok {
			*target = value
		}
	}
	if value, ok := os.LookupEnv("WAGOPHER_PORT"); ok {
		port, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("parse WAGOPHER_PORT: %w", err)
		}
		cfg.Port = port
	}
	if value, ok := os.LookupEnv("WAGOPHER_DEBUG"); ok {
		debug, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("parse WAGOPHER_DEBUG: %w", err)
		}
		cfg.Debug = debug
	}
	return nil
}

func applyFlags(args []string, configFile string, cfg *Config) error {
	flags := flag.NewFlagSet("wagopher", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	flags.StringVar(&cfg.ConfigFile, "config", configFile, "configuration file")
	flags.StringVar(&cfg.DataDir, "data", cfg.DataDir, "data directory")
	flags.StringVar(&cfg.Host, "host", cfg.Host, "dashboard bind address")
	flags.IntVar(&cfg.Port, "port", cfg.Port, "dashboard port")
	flags.BoolVar(&cfg.Debug, "debug", cfg.Debug, "enable debug logging and localhost pprof")
	flags.StringVar(&cfg.PairPhone, "pair-phone", cfg.PairPhone, "pair using a phone number")
	flags.BoolVar(&cfg.Version, "version", false, "print version")
	flags.StringVar(&cfg.DefaultCountryCode, "country-code", cfg.DefaultCountryCode, "default country calling code")
	registerDevFakeFlag(flags, &cfg.DevFake)
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse command-line flags: %w", err)
	}
	return nil
}

func (cfg Config) Validate() error {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return errors.New("data directory must not be empty")
	}
	if strings.TrimSpace(cfg.Host) == "" {
		return errors.New("host must not be empty")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	if cfg.LogLevel != "warn" && cfg.LogLevel != "debug" {
		return errors.New("log level must be warn or debug")
	}
	return nil
}
