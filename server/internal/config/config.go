package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DatabaseURL    string
	HTTPAddr       string
	Token          string
	S3Endpoint     string
	S3Region       string
	S3Bucket       string
	S3AccessKey    string
	S3SecretKey    string
	S3UsePathStyle bool
}

func Load() (Config, error) {
	cfg := Config{
		DatabaseURL: os.Getenv("DATABASE_URL"),
		HTTPAddr:    os.Getenv("HTTP_ADDR"),
		Token:       os.Getenv("TOKEN"),
		S3Endpoint:  strings.TrimRight(os.Getenv("S3_ENDPOINT"), "/"),
		S3Region:    os.Getenv("S3_REGION"),
		S3Bucket:    os.Getenv("S3_BUCKET"),
		S3AccessKey: os.Getenv("S3_ACCESS_KEY"),
		S3SecretKey: os.Getenv("S3_SECRET_KEY"),
	}
	pathStyle := strings.TrimSpace(os.Getenv("S3_USE_PATH_STYLE"))

	var missing []string
	require := func(name, value string) {
		if value == "" {
			missing = append(missing, name)
		}
	}
	require("DATABASE_URL", cfg.DatabaseURL)
	require("HTTP_ADDR", cfg.HTTPAddr)
	require("TOKEN", cfg.Token)
	require("S3_ENDPOINT", cfg.S3Endpoint)
	require("S3_REGION", cfg.S3Region)
	require("S3_BUCKET", cfg.S3Bucket)
	require("S3_ACCESS_KEY", cfg.S3AccessKey)
	require("S3_SECRET_KEY", cfg.S3SecretKey)
	require("S3_USE_PATH_STYLE", pathStyle)
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing environment variables: %s", strings.Join(missing, ", "))
	}

	parsed, err := strconv.ParseBool(pathStyle)
	if err != nil {
		return Config{}, fmt.Errorf("S3_USE_PATH_STYLE must be true or false")
	}
	cfg.S3UsePathStyle = parsed

	u, err := url.Parse(cfg.S3Endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return Config{}, fmt.Errorf("S3_ENDPOINT must be an absolute http or https URL")
	}
	return cfg, nil
}
