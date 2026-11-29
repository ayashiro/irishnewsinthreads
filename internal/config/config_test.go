package config

import (
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	for _, key := range []string{
		"GEMINI_API_KEY",
		"GEMINI_MODEL",
		"PROMPTS_DIR",
		"THREADS_USER_ID",
		"THREADS_ACCESS_TOKEN",
		"THREADS_TOPIC_TAG",
		"POST_LANGUAGE",
		"NEWS_COUNT",
		"DRY_RUN",
	} {
		t.Setenv(key, "")
	}

	cfg := Load()

	if cfg.GeminiModel != DefaultGeminiModel {
		t.Errorf("GeminiModel = %q, want %q", cfg.GeminiModel, DefaultGeminiModel)
	}
	if cfg.PromptsDir != DefaultPromptsDir {
		t.Errorf("PromptsDir = %q, want %q", cfg.PromptsDir, DefaultPromptsDir)
	}
	if cfg.ThreadsTopicTag != DefaultThreadsTopicTag {
		t.Errorf("ThreadsTopicTag = %q, want %q", cfg.ThreadsTopicTag, DefaultThreadsTopicTag)
	}
	if cfg.PostLanguage != DefaultPostLanguage {
		t.Errorf("PostLanguage = %q, want %q", cfg.PostLanguage, DefaultPostLanguage)
	}
	if cfg.NewsCount != DefaultNewsCount {
		t.Errorf("NewsCount = %d, want %d", cfg.NewsCount, DefaultNewsCount)
	}
	if cfg.DryRun {
		t.Error("DryRun = true, want false")
	}
}

func TestLoadCustomValues(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "  key-123  ")
	t.Setenv("GEMINI_MODEL", "gemini-custom")
	t.Setenv("PROMPTS_DIR", "/custom/prompts")
	t.Setenv("THREADS_USER_ID", "user-42")
	t.Setenv("THREADS_ACCESS_TOKEN", "tok-99")
	t.Setenv("THREADS_TOPIC_TAG", "Ireland")
	t.Setenv("POST_LANGUAGE", "EN")
	t.Setenv("NEWS_COUNT", "7")
	t.Setenv("DRY_RUN", "1")

	cfg := Load()

	if cfg.GeminiAPIKey != "key-123" {
		t.Errorf("GeminiAPIKey = %q, want %q", cfg.GeminiAPIKey, "key-123")
	}
	if cfg.GeminiModel != "gemini-custom" {
		t.Errorf("GeminiModel = %q, want %q", cfg.GeminiModel, "gemini-custom")
	}
	if cfg.PromptsDir != "/custom/prompts" {
		t.Errorf("PromptsDir = %q, want %q", cfg.PromptsDir, "/custom/prompts")
	}
	if cfg.ThreadsUserID != "user-42" {
		t.Errorf("ThreadsUserID = %q, want %q", cfg.ThreadsUserID, "user-42")
	}
	if cfg.ThreadsAccessToken != "tok-99" {
		t.Errorf("ThreadsAccessToken = %q, want %q", cfg.ThreadsAccessToken, "tok-99")
	}
	if cfg.ThreadsTopicTag != "Ireland" {
		t.Errorf("ThreadsTopicTag = %q, want %q", cfg.ThreadsTopicTag, "Ireland")
	}
	if cfg.PostLanguage != "en" {
		t.Errorf("PostLanguage = %q, want %q", cfg.PostLanguage, "en")
	}
	if cfg.NewsCount != 7 {
		t.Errorf("NewsCount = %d, want 7", cfg.NewsCount)
	}
	if !cfg.DryRun {
		t.Error("DryRun = false, want true")
	}
}

func TestLoadInvalidNewsCountFallsBackToDefault(t *testing.T) {
	cases := []string{"0", "-1", "11", "abc"}
	for _, val := range cases {
		t.Run(val, func(t *testing.T) {
			t.Setenv("NEWS_COUNT", val)
			cfg := Load()
			if cfg.NewsCount != DefaultNewsCount {
				t.Errorf("NEWS_COUNT=%q gave %d, want %d", val, cfg.NewsCount, DefaultNewsCount)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name      string
		cfg       Config
		wantErr   bool
		wantParts []string
	}{
		{
			name: "valid publish config",
			cfg: Config{
				GeminiAPIKey:       "gkey",
				ThreadsUserID:      "uid",
				ThreadsAccessToken: "tok",
				DryRun:             false,
			},
			wantErr: false,
		},
		{
			name: "valid dry run without threads credentials",
			cfg: Config{
				GeminiAPIKey: "gkey",
				DryRun:       true,
			},
			wantErr: false,
		},
		{
			name: "missing gemini key in dry run",
			cfg: Config{
				DryRun: true,
			},
			wantErr:   true,
			wantParts: []string{"GEMINI_API_KEY"},
		},
		{
			name:      "missing all credentials in publish mode",
			cfg:       Config{DryRun: false},
			wantErr:   true,
			wantParts: []string{"GEMINI_API_KEY", "THREADS_USER_ID", "THREADS_ACCESS_TOKEN"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err = %v, wantErr %v", err, tc.wantErr)
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("Validate() error %q does not mention %q", err.Error(), part)
				}
			}
		})
	}
}
