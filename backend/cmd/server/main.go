// Command server runs the AmiVoxDev backend API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"amivoxdev/internal/actions"
	"amivoxdev/internal/agent"
	"amivoxdev/internal/amivoice"
	"amivoxdev/internal/config"
	"amivoxdev/internal/github"
	"amivoxdev/internal/httpapi"
	"amivoxdev/internal/openai"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	cfg, err := config.Load()
	if err != nil {
		log.Error("invalid configuration", "error", err.Error())
		os.Exit(1)
	}

	gh := github.NewClient(cfg.GitHubAPIURL, cfg.GitHubToken, nil)
	llm := openai.NewClient(cfg.OpenAIBaseURL, cfg.OpenAIModel, cfg.OpenAIAPIKey, nil)
	pending := actions.NewStore()
	recognizer := amivoice.NewClient(cfg.AmiVoiceEndpoint, cfg.AmiVoiceEngine, cfg.AmiVoiceAPIKey, nil)

	srv := &http.Server{
		Addr: ":" + cfg.Port,
		Handler: httpapi.New(cfg, log, httpapi.Deps{
			Transcriber:      recognizer.WithProfileWords(cfg.AmiVoiceProfileWords),
			PlainTranscriber: recognizer,
			GitHub:           gh,
			LLM:              llm,
			// The agent gets GitHub through a read-only interface and can only
			// propose writes; the confirm endpoint is what executes them.
			Agent:    agent.New(llm, gh, pending, log),
			Sessions: agent.NewSessionStore(),
			Actions:  pending,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		// WriteTimeout stays unset: SSE responses are long-lived. Each handler
		// bounds its own work with a context deadline instead.
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Info("server starting",
			"port", cfg.Port,
			"amivoice_configured", cfg.AmiVoiceAPIKey.IsSet(),
			"openai_configured", cfg.OpenAIAPIKey.IsSet(),
			"github_configured", cfg.GitHubToken.IsSet(),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "error", err.Error())
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown failed", "error", err.Error())
	}
	log.Info("server stopped")
}
