package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultFirestoreDatabaseID = "ireland-news"
	DefaultTimezone            = "Europe/Dublin"
	DefaultThreadsTopicTag     = "アイルランド生活"
	DefaultNewsCount           = 5
	MinNewsCount               = 1
	MaxNewsCount               = 8
)

// Config holds application configuration loaded from environment variables.
type Config struct {
	GCPProjectID        string
	FirestoreDatabaseID string
	Timezone            string
	EditionID           string
	NewsCount           int
	ThreadsUserID       string
	ThreadsAccessToken  string
	ThreadsTopicTag     string
	DryRun              bool
}

// Load reads configuration from environment variables with sensible defaults.
func Load() Config {
	return Config{
		GCPProjectID:        strings.TrimSpace(os.Getenv("GCP_PROJECT_ID")),
		FirestoreDatabaseID: getEnvOrDefault("FIRESTORE_DATABASE_ID", DefaultFirestoreDatabaseID),
		Timezone:            getEnvOrDefault("TIMEZONE", DefaultTimezone),
		EditionID:           strings.TrimSpace(os.Getenv("EDITION_ID")),
		NewsCount:           parseIntInRangeEnv("NEWS_COUNT", DefaultNewsCount, MinNewsCount, MaxNewsCount),
		ThreadsUserID:       strings.TrimSpace(os.Getenv("THREADS_USER_ID")),
		ThreadsAccessToken:  strings.TrimSpace(os.Getenv("THREADS_ACCESS_TOKEN")),
		ThreadsTopicTag:     getEnvOrDefault("THREADS_TOPIC_TAG", DefaultThreadsTopicTag),
		DryRun:              parseBoolEnv("DRY_RUN", false),
	}
}

// Validate checks that all required settings and credentials are valid.
func (c Config) Validate() error {
	var errs []error
	if c.GCPProjectID == "" {
		errs = append(errs, errors.New("GCP_PROJECT_ID is not set"))
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		errs = append(errs, fmt.Errorf("invalid TIMEZONE %q: %w", c.Timezone, err))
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
