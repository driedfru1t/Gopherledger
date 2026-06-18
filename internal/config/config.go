package config

import (
	"errors"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type Config struct {
	ServerHost string `yaml:"server_host"`
	ServerPort int    `yaml:"server_port"`
	LogLevel   string `yaml:"log_level"`
	Interval   int    `yaml:"accrual_interval_seconds"`
	Workers    int    `yaml:"worker_concurrency"`
}

func Load() (*Config, error) {
	cfg := &Config{
		ServerHost: "localhost",
		ServerPort: 8080,
		LogLevel:   "info",
		Interval:   5,
		Workers:    10,
	}

	file, err := os.ReadFile("config.yaml")

	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}

	if err != nil {
		return nil, fmt.Errorf("error reading config file: %w", err)
	}

	err = yaml.Unmarshal(file, cfg)
	if err != nil {
		return nil, fmt.Errorf("error parsing yaml: %w", err)
	}

	return cfg, nil
}
