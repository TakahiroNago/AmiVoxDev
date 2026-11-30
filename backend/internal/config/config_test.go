package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const testSecret = "sk-super-secret-value-12345"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(env(nil))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Port != DefaultPort {
		t.Errorf("Port = %q", cfg.Port)
	}
	if cfg.AmiVoiceEndpoint != DefaultAmiVoiceEndpoint {
		t.Errorf("AmiVoiceEndpoint = %q", cfg.AmiVoiceEndpoint)
	}
	if !strings.Contains(cfg.AmiVoiceEndpoint, "/nolog/") {
		t.Errorf("default AmiVoice endpoint must be the no-log endpoint, got %q", cfg.AmiVoiceEndpoint)
	}
	if len(cfg.AllowedOrigins) != 1 || cfg.AllowedOrigins[0] != DefaultAllowedOrigin {
		t.Errorf("AllowedOrigins = %v", cfg.AllowedOrigins)
	}
	if cfg.AmiVoiceAPIKey.IsSet() || cfg.OpenAIAPIKey.IsSet() || cfg.GitHubToken.IsSet() {
		t.Error("keys must be unset by default")
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := LoadFrom(env(map[string]string{
		"PORT":             "9000",
		"ALLOWED_ORIGINS":  "http://localhost:5173/, https://example.com",
		"AMIVOICE_API_KEY": "  " + testSecret + "  ",
		"AMIVOICE_ENGINE":  "-a2-ja-general",
		"OPENAI_BASE_URL":  "https://api.openai.com/v1/",
	}))
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.Port != "9000" || cfg.AmiVoiceEngine != "-a2-ja-general" {
		t.Errorf("overrides not applied: %+v", cfg)
	}
	if got := cfg.AllowedOrigins; len(got) != 2 || got[0] != "http://localhost:5173" || got[1] != "https://example.com" {
		t.Errorf("AllowedOrigins = %v", got)
	}
	if cfg.AmiVoiceAPIKey.Reveal() != testSecret {
		t.Error("secret must be trimmed and revealable")
	}
	if cfg.OpenAIBaseURL != "https://api.openai.com/v1" {
		t.Errorf("OpenAIBaseURL = %q", cfg.OpenAIBaseURL)
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	cases := map[string]map[string]string{
		"wildcard origin": {"ALLOWED_ORIGINS": "*"},
		"bad origin":      {"ALLOWED_ORIGINS": "not-a-url"},
		"bad endpoint":    {"AMIVOICE_ENDPOINT": "ftp://example.com"},
		"bad github url":  {"GITHUB_API_URL": "api.github.com"},
		"word no reading": {"AMIVOICE_PROFILE_WORDS": "Tauri"},
		"word empty":      {"AMIVOICE_PROFILE_WORDS": "Tauri たうり||Rust らすと"},
		"word colon":      {"AMIVOICE_PROFILE_WORDS": "a:b えーびー"},
		"word newline":    {"AMIVOICE_PROFILE_WORDS": "Tauri たうり\nprofileId=x y"},
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadFrom(env(m)); err == nil {
				t.Error("expected error")
			}
		})
	}
}

func TestSecretNeverLeaks(t *testing.T) {
	s := NewSecret(testSecret)
	cfg := Config{AmiVoiceAPIKey: s, OpenAIAPIKey: s, GitHubToken: s}

	var logBuf bytes.Buffer
	textLog := slog.New(slog.NewTextHandler(&logBuf, nil))
	jsonLog := slog.New(slog.NewJSONHandler(&logBuf, nil))
	textLog.Info("cfg", "secret", s, "config", cfg, "ptr", &s)
	jsonLog.Info("cfg", "secret", s, "config", cfg, "ptr", &s)

	jsonBytes, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	outputs := map[string]string{
		"%v":    fmt.Sprintf("%v", s),
		"%+v":   fmt.Sprintf("%+v", cfg),
		"%#v":   fmt.Sprintf("%#v", cfg),
		"%s":    fmt.Sprintf("%s", s),
		"%q":    fmt.Sprintf("%q", s),
		"ptr":   fmt.Sprintf("%v %+v", &s, &cfg),
		"error": fmt.Errorf("failed with %v", s).Error(),
		"json":  string(jsonBytes),
		"slog":  logBuf.String(),
	}
	for name, out := range outputs {
		if strings.Contains(out, testSecret) {
			t.Errorf("%s output leaks the secret: %s", name, out)
		}
	}
	if !strings.Contains(outputs["%v"], "REDACTED") {
		t.Errorf("expected redaction marker, got %q", outputs["%v"])
	}
}

func TestProfileWords(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"default engine gets the built-in list", nil, DefaultAmiVoiceProfileWords},
		{"other engines get none by default", map[string]string{"AMIVOICE_ENGINE": "-a2-ja-general"}, ""},
		{"off disables", map[string]string{"AMIVOICE_PROFILE_WORDS": "OFF"}, ""},
		{"custom replaces the list", map[string]string{"AMIVOICE_PROFILE_WORDS": " Tauri たうり | Deno での 固有名詞 "}, "Tauri たうり|Deno での 固有名詞"},
		{"custom applies to other engines", map[string]string{"AMIVOICE_ENGINE": "-a2-ja-general", "AMIVOICE_PROFILE_WORDS": "Tauri  1.0"}, "Tauri  1.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadFrom(env(tc.env))
			if err != nil {
				t.Fatalf("LoadFrom: %v", err)
			}
			if cfg.AmiVoiceProfileWords != tc.want {
				t.Errorf("got %q, want %q", cfg.AmiVoiceProfileWords, tc.want)
			}
		})
	}
	// The built-in list must itself pass validation.
	if got, err := profileWords(DefaultAmiVoiceProfileWords, DefaultAmiVoiceEngine); err != nil || got != DefaultAmiVoiceProfileWords {
		t.Errorf("default list: got %q, err %v", got, err)
	}
}
