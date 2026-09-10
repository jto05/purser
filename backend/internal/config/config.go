package config

import (
	"fmt"
	"os"
)

// Config holds all runtime configuration, loaded from environment variables.
// Values are never hardcoded — see .env.example for the full list.
type Config struct {
	Port          string
	DatabaseURL   string
	S3Bucket      string
	AWSRegion     string
	SessionSecret string
}

func Load() (Config, error) {
	cfg := Config{
		Port:          getEnv("PORT", "8080"),
		DatabaseURL:   os.Getenv("DATABASE_URL"),
		S3Bucket:      os.Getenv("S3_BUCKET"),
		AWSRegion:     getEnv("AWS_REGION", "us-east-1"),
		SessionSecret: os.Getenv("SESSION_SECRET"),
	}

	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("DATABASE_URL is required")
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
