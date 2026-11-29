package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

const (
	DefaultGeminiModel     = "gemini-4-hydrogen"
	DefaultPromptsDir      = "prompts"
	DefaultThreadsTopicTag = "アイルランド生活"
	DefaultPostLanguage    = "ja"
	DefaultNewsCount       = 5
	MinNewsCount           = 1
	MaxNewsCount           = 10
)

// Config holds application configuration loaded from environment variables.
type Config struct {
	GeminiAPIKey       string
	GeminiModel        string
	PromptsDir         string
	ThreadsUserID      string
	ThreadsAccessToken string
	ThreadsTopicTag    string
	PostLanguage       string
	NewsCount          int
	DryRun             bool
}

// Load reads configuration from environment variables with sensible defaults.
func Load() Config {
	return Config{
		GeminiAPIKey:       strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModel:        getEnvOrDefault("GEMINI_MODEL", DefaultGeminiModel),
		PromptsDir:         getEnvOrDefault("PROMPTS_DIR", DefaultPromptsDir),
		ThreadsUserID:      strings.TrimSpace(os.Getenv("THREADS_USER_ID")),
		ThreadsAccessToken: strings.TrimSpace(os.Getenv("THREADS_ACCESS_TOKEN")),
		ThreadsTopicTag:    getEnvOrDefault("THREADS_TOPIC_TAG", DefaultThreadsTopicTag),
		PostLanguage:       normalizeLanguage(getEnvOrDefault("POST_LANGUAGE", DefaultPostLanguage)),
		NewsCount:          parseIntInRangeEnv("NEWS_COUNT", DefaultNewsCount, MinNewsCount, MaxNewsCount),
		DryRun:             parseBoolEnv("DRY_RUN", false),
	}
}

// Validate checks that all required credentials are present for the selected mode.
func (c Config) Validate() error {
	var errs []error
	if c.GeminiAPIKey == "" {
		errs = append(errs, errors.New("GEMINI_API_KEY is not set"))
	}
	if !c.DryRun {
		if c.ThreadsUserID == "" {
			errs = append(errs, errors.New("THREADS_USER_ID is not set"))
		}
		if c.ThreadsAccessToken == "" {
			errs = append(errs, errors.New("THREADS_ACCESS_TOKEN is not set"))
		}
	}
	return errors.Join(errs...)
}

func normalizeLanguage(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "en") {
		return "en"
	}
	return "ja"
}

func getEnvOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parseIntInRangeEnv(key string, fallback, minVal, maxVal int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < minVal || n > maxVal {
		return fallback
	}
	return n
}

func parseBoolEnv(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	return strings.EqualFold(v, "true") || v == "1"
}
