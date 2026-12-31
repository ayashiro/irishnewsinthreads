package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"
	_ "time/tzdata"

	"threads-news/internal/config"
	"threads-news/internal/firestore"
	"threads-news/internal/job"
	"threads-news/internal/threads"
)

const jobTimeout = 9 * time.Minute

func main() {
	if err := execute(os.Stdout); err != nil {
		os.Exit(1)
	}
}

func execute(stdout io.Writer) error {
	logger := slog.New(slog.NewJSONHandler(stdout, nil))
	cfg := config.Load()

	if err := cfg.Validate(); err != nil {
		logger.Error("invalid configuration", "error", err)
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
	defer cancel()

	firestoreClient := firestore.NewClient(cfg.GCPProjectID, cfg.FirestoreDatabaseID)
	var threadsClient job.ThreadsClient
	if !cfg.DryRun {
		threadsClient = threads.NewClient(cfg.ThreadsUserID, cfg.ThreadsAccessToken)
	}
	runner := job.NewRunner(firestoreClient, threadsClient, job.WithLogger(logger))

	out, err := runner.Run(ctx, cfg)
	if err != nil {
		logger.Error("job failed", "error", err)
		return err
	}

	if err := writeJSON(stdout, out); err != nil {
		logger.Error("failed to encode job output", "error", err)
		return err
	}

	if !cfg.DryRun {
		logger.Info("job completed successfully")
	}
	return nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encode json output: %w", err)
	}
	return nil
}
