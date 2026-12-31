package config

import (
	"strings"
	"testing"
	_ "time/tzdata"
)

func TestLoadDefaults(t *testing.T) {
	for _, key := range []string{
		"GCP_PROJECT_ID",
		"FIRESTORE_DATABASE_ID",
		"TIMEZONE",
		"EDITION_ID",
		"NEWS_COUNT",
		"THREADS_USER_ID",
		"THREADS_ACCESS_TOKEN",
		"THREADS_TOPIC_TAG",
		"DRY_RUN",
	} {
		t.Setenv(key, "")
	}

	cfg := Load()
	if cfg.FirestoreDatabaseID != DefaultFirestoreDatabaseID {
		t.Errorf("FirestoreDatabaseID = %q, want %q", cfg.FirestoreDatabaseID, DefaultFirestoreDatabaseID)
	}
	if cfg.Timezone != DefaultTimezone {
		t.Errorf("Timezone = %q, want %q", cfg.Timezone, DefaultTimezone)
	}
	if cfg.ThreadsTopicTag != DefaultThreadsTopicTag {
		t.Errorf("ThreadsTopicTag = %q, want %q", cfg.ThreadsTopicTag, DefaultThreadsTopicTag)
	}
	if cfg.NewsCount != DefaultNewsCount {
		t.Errorf("NewsCount = %d, want %d", cfg.NewsCount, DefaultNewsCount)
	}
	if cfg.DryRun {
		t.Error("DryRun = true, want false")
	}
}

func TestLoadCustomValuesAndBounds(t *testing.T) {
	t.Setenv("GCP_PROJECT_ID", " renbaitter ")
	t.Setenv("FIRESTORE_DATABASE_ID", "custom-db")
	t.Setenv("TIMEZONE", "UTC")
	t.Setenv("EDITION_ID", "2026-12-24-am")
	t.Setenv("NEWS_COUNT", "8")
	t.Setenv("THREADS_USER_ID", "12345")
	t.Setenv("THREADS_ACCESS_TOKEN", "secret-token")
	t.Setenv("THREADS_TOPIC_TAG", "アイルランドニュース")
	t.Setenv("DRY_RUN", "true")

	cfg := Load()
	if cfg.GCPProjectID != "renbaitter" || cfg.FirestoreDatabaseID != "custom-db" || cfg.Timezone != "UTC" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.EditionID != "2026-12-24-am" || cfg.NewsCount != 8 || !cfg.DryRun {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	// Out-of-range NEWS_COUNT (>8, <1, non-integer) falls back to default 5.
	for _, bad := range []string{"0", "9", "10", "abc"} {
		t.Setenv("NEWS_COUNT", bad)
		if got := Load().NewsCount; got != DefaultNewsCount {
			t.Errorf("NEWS_COUNT=%q -> %d, want %d", bad, got, DefaultNewsCount)
		}
	}

	t.Setenv("DRY_RUN", "1")
	if !Load().DryRun {
		t.Error("DRY_RUN=1 should be true")
	}
}

func TestValidate(t *testing.T) {
	t.Run("valid non-dry-run", func(t *testing.T) {
		cfg := Config{
			GCPProjectID:        "renbaitter",
			FirestoreDatabaseID: DefaultFirestoreDatabaseID,
			Timezone:            DefaultTimezone,
			ThreadsUserID:       "123",
			ThreadsAccessToken:  "tok",
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("valid dry-run without threads credentials", func(t *testing.T) {
		cfg := Config{
			GCPProjectID:        "renbaitter",
			FirestoreDatabaseID: DefaultFirestoreDatabaseID,
			Timezone:            DefaultTimezone,
			DryRun:              true,
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("missing required fields and invalid timezone", func(t *testing.T) {
		cfg := Config{
			Timezone: "Invalid/Zone",
			DryRun:   false,
		}
		err := cfg.Validate()
		if err == nil {
			t.Fatal("expected validation error")
		}
		msg := err.Error()
		for _, want := range []string{"GCP_PROJECT_ID", "TIMEZONE", "THREADS_USER_ID", "THREADS_ACCESS_TOKEN"} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q does not mention %q", msg, want)
			}
		}
	})
}
