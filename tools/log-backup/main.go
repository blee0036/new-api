// Command log-backup moves old new-api log files to S3-compatible object
// storage such as Backblaze B2, Cloudflare R2 or Amazon S3. Run it from cron.
//
// It reads its settings from the .env file next to the program (see
// .env.example), uploads every file under LOG_DIR that matches INCLUDE and was
// last modified more than OLDER_THAN_DAYS days ago, and deletes each file once
// the store has it. It exits with status 1 when any file failed, so that cron
// reports it.
package main

import (
	"context"
	"errors"
	"flag"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	log.SetOutput(os.Stdout)
	envPath := flag.String("env", "", "the settings file (default: .env next to the program)")
	dryRun := flag.Bool("dry-run", false, "list the files that would be backed up, and change nothing")
	flag.Parse()
	os.Exit(run(*envPath, *dryRun))
}

func run(envPath string, dryRun bool) int {
	if envPath == "" {
		program, err := os.Executable()
		if err != nil {
			log.Printf("find the program directory: %v", err)
			return 2
		}
		if resolved, err := filepath.EvalSymlinks(program); err == nil {
			program = resolved
		}
		envPath = filepath.Join(filepath.Dir(program), ".env")
	}
	// Without the file, the settings can still come from the environment.
	if err := loadEnvFile(envPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("read %s: %v", envPath, err)
		return 2
	}
	cfg, err := loadConfig()
	if err != nil {
		log.Printf("settings (%s): %v", envPath, err)
		return 2
	}

	files, err := findFiles(cfg, time.Now())
	if err != nil {
		log.Printf("list %s: %v", cfg.LogDir, err)
		return 1
	}
	var total int64
	for _, f := range files {
		total += f.Size
	}
	if dryRun {
		for _, f := range files {
			log.Printf("would upload %s -> s3://%s/%s (%s)", f.Path, cfg.Bucket, f.Key, formatSize(f.Size))
		}
		log.Printf("dry run: %d files, %s", len(files), formatSize(total))
		return 0
	}
	if len(files) == 0 {
		log.Printf("nothing to back up in %s", cfg.LogDir)
		return 0
	}

	unlock, err := lockFile(filepath.Join(filepath.Dir(envPath), "log-backup.lock"))
	if err != nil {
		log.Printf("lock: %v", err)
		return 1
	}
	defer unlock()

	client, err := newClient(cfg)
	if err != nil {
		log.Printf("S3 client: %v", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("backing up %d files (%s) from %s to s3://%s/%s", len(files), formatSize(total), cfg.LogDir, cfg.Bucket, cfg.Prefix)
	result := backupAll(ctx, client, cfg, files)
	log.Printf("done: %d uploaded (%s), %d already in the bucket, %d failed",
		result.Uploaded, formatSize(result.UploadedBytes), result.AlreadyStored, result.Failed)
	if result.Failed > 0 || ctx.Err() != nil {
		return 1
	}
	return 0
}
