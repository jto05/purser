// Package config loads the API's runtime settings from environment
// variables.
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

// Load reads Config from the environment, applying defaults (PORT=8080,
// AWS_REGION=us-east-1). It returns an error if DATABASE_URL is unset.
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

// getEnv returns the environment variable key, or fallback if it is unset
// or empty.
func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
