// Package config loads application settings from environment variables.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
)

// Secret holds a sensitive value such as an API key.
// It never reveals its value through fmt, slog or JSON.
type Secret struct {
	value string
}

const redacted = "[REDACTED]"

// NewSecret wraps a sensitive value.
func NewSecret(v string) Secret { return Secret{value: strings.TrimSpace(v)} }

// Reveal returns the raw value. Call it only where the value is sent to the
// service it belongs to.
func (s Secret) Reveal() string { return s.value }

// IsSet reports whether a non-empty value is configured.
func (s Secret) IsSet() bool { return s.value != "" }

func (s Secret) String() string   { return redacted }
func (s Secret) GoString() string { return redacted }

// LogValue implements slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON implements json.Marshaler.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText implements encoding.TextMarshaler.
func (s Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Config is the full application configuration.
type Config struct {
	Port           string
	AllowedOrigins []string

	AmiVoiceAPIKey   Secret
	AmiVoiceEndpoint string
	AmiVoiceEngine   string
	// AmiVoiceProfileWords is the raw profileWords value ("表記 読み|表記 読み"),
	// or empty when word registration is off.
	AmiVoiceProfileWords string

	OpenAIAPIKey  Secret
	OpenAIBaseURL string
	OpenAIModel   string

	GitHubToken  Secret
	GitHubAPIURL string
}

// Defaults for optional settings.
const (
	DefaultPort             = "8787"
	DefaultAllowedOrigin    = "http://localhost:5273"
	DefaultAmiVoiceEndpoint = "https://acp-api.amivoice.com/v1/nolog/recognize"
	DefaultAmiVoiceEngine   = "-a-general"
	// DefaultAmiVoiceProfileWords registers the technical terms this app
	// hears most. The "表記 読み" form is the one for hybrid engines such as
	// -a-general, so it is applied only with the default engine. An underscore
	// in 表記 is output as a space.
	// https://docs.amivoice.com/amivoice-api/manual/user-dictionary-request-based
	DefaultAmiVoiceProfileWords = "Tauri たうり|Rust らすと|GitHub ぎっとはぶ|Issue いしゅー|" +
		"help_wanted へるぷうぉんてっど|good_first_issue ぐっどふぁーすといしゅー|" +
		"Pull_Request ぷるりくえすと|React りあくと|TypeScript たいぷすくりぷと"
	// ProfileWordsOff is the AMIVOICE_PROFILE_WORDS value that turns word
	// registration off.
	ProfileWordsOff = "off"

	DefaultOpenAIBaseURL = "https://api.openai.com/v1"
	DefaultOpenAIModel   = "gpt-6.2-sol"
	DefaultGitHubAPIURL  = "https://api.github.com"
)

// Load reads configuration from the process environment.
func Load() (Config, error) { return LoadFrom(os.Getenv) }

// LoadFrom reads configuration using the given lookup function.
// API keys are optional at startup: a missing key only disables the feature
// that needs it, and is reported by the status endpoint.
func LoadFrom(getenv func(string) string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}

	cfg := Config{
		Port:             get("PORT", DefaultPort),
		AllowedOrigins:   splitList(get("ALLOWED_ORIGINS", DefaultAllowedOrigin)),
		AmiVoiceAPIKey:   NewSecret(getenv("AMIVOICE_API_KEY")),
		AmiVoiceEndpoint: get("AMIVOICE_ENDPOINT", DefaultAmiVoiceEndpoint),
		AmiVoiceEngine:   get("AMIVOICE_ENGINE", DefaultAmiVoiceEngine),
		OpenAIAPIKey:     NewSecret(getenv("OPENAI_API_KEY")),
		OpenAIBaseURL:    strings.TrimRight(get("OPENAI_BASE_URL", DefaultOpenAIBaseURL), "/"),
		OpenAIModel:      get("OPENAI_MODEL", DefaultOpenAIModel),
		GitHubToken:      NewSecret(getenv("GITHUB_TOKEN")),
		GitHubAPIURL:     strings.TrimRight(get("GITHUB_API_URL", DefaultGitHubAPIURL), "/"),
	}

	words, err := profileWords(getenv("AMIVOICE_PROFILE_WORDS"), cfg.AmiVoiceEngine)
	if err != nil {
		return Config{}, fmt.Errorf("AMIVOICE_PROFILE_WORDS: %w", err)
	}
	cfg.AmiVoiceProfileWords = words

	for name, raw := range map[string]string{
		"AMIVOICE_ENDPOINT": cfg.AmiVoiceEndpoint,
		"OPENAI_BASE_URL":   cfg.OpenAIBaseURL,
		"GITHUB_API_URL":    cfg.GitHubAPIURL,
	} {
		if err := validateURL(raw); err != nil {
			return Config{}, fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, o := range cfg.AllowedOrigins {
		if o == "*" {
			return Config{}, fmt.Errorf("ALLOWED_ORIGINS: wildcard origin is not allowed")
		}
		if err := validateURL(o); err != nil {
			return Config{}, fmt.Errorf("ALLOWED_ORIGINS: %w", err)
		}
	}
	return cfg, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, strings.TrimRight(p, "/"))
		}
	}
	return out
}

func validateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("URL must be http(s) with a host")
	}
	return nil
}

// profileWords resolves the word-registration setting. Unset means the
// built-in list with the default engine and nothing with any other engine,
// because end-to-end engines use a different entry format.
func profileWords(raw, engine string) (string, error) {
	raw = strings.TrimSpace(raw)
	switch {
	case strings.EqualFold(raw, ProfileWordsOff):
		return "", nil
	case raw == "":
		if engine == DefaultAmiVoiceEngine {
			return DefaultAmiVoiceProfileWords, nil
		}
		return "", nil
	}
	var entries []string
	for _, e := range strings.Split(raw, "|") {
		e = strings.TrimSpace(e)
		if e == "" {
			return "", fmt.Errorf("empty entry")
		}
		if strings.ContainsFunc(e, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return "", fmt.Errorf("control characters are not allowed")
		}
		// Every documented form is "表記<space>…": 表記 itself cannot contain a
		// space or a colon.
		written, rest, ok := strings.Cut(e, " ")
		if !ok || written == "" || strings.TrimSpace(rest) == "" {
			return "", fmt.Errorf("each entry must be \"表記 読み\"")
		}
		if strings.Contains(written, ":") {
			return "", fmt.Errorf("表記 cannot contain a colon")
		}
		entries = append(entries, e)
	}
	return strings.Join(entries, "|"), nil
}
