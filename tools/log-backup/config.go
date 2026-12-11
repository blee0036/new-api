package main

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
)

type config struct {
	LogDir      string
	Include     []string
	OlderThan   time.Duration
	Concurrency int

	Endpoint     string
	Secure       bool
	Region       string
	Bucket       string
	AccessKey    string
	SecretKey    string
	Prefix       string
	BucketLookup minio.BucketLookupType

	// transport replaces the default HTTP transport; tests use it to trust
	// their TLS server.
	transport http.RoundTripper
}

// loadEnvFile sets the KEY=VALUE lines of path as environment variables.
// A variable that is already set keeps its value, so the environment can
// override the file. Blank lines and lines starting with # are skipped; an
// "export " prefix and quotes around the value are allowed.
func loadEnvFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for lineNumber := 1; scanner.Scan(); lineNumber++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, found := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !found || key == "" {
			return fmt.Errorf("%s:%d: expected KEY=VALUE", path, lineNumber)
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if _, set := os.LookupEnv(key); !set {
			if err := os.Setenv(key, value); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

// loadConfig reads the configuration from the environment.
func loadConfig() (config, error) {
	cfg := config{
		LogDir:    os.Getenv("LOG_DIR"),
		Region:    os.Getenv("S3_REGION"),
		Bucket:    os.Getenv("S3_BUCKET"),
		AccessKey: os.Getenv("S3_ACCESS_KEY_ID"),
		SecretKey: os.Getenv("S3_SECRET_ACCESS_KEY"),
		Prefix:    strings.Trim(os.Getenv("S3_PREFIX"), "/"),
	}
	var problems []string
	for _, name := range []string{"LOG_DIR", "S3_ENDPOINT", "S3_BUCKET", "S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY"} {
		if os.Getenv(name) == "" {
			problems = append(problems, name+" is required")
		}
	}

	include := cmp.Or(os.Getenv("INCLUDE"), "traffic-audit/*.jsonl.gz,oneapi-*.log")
	for pattern := range strings.SplitSeq(include, ",") {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if strings.HasPrefix(pattern, "/") || strings.Contains(pattern, "..") {
			problems = append(problems, fmt.Sprintf("INCLUDE pattern %q must stay inside LOG_DIR", pattern))
		}
		cfg.Include = append(cfg.Include, pattern)
	}
	if len(cfg.Include) == 0 {
		problems = append(problems, "INCLUDE has no pattern")
	}

	// A file written within the last day may still be open, so at least one.
	days, err := strconv.Atoi(cmp.Or(os.Getenv("OLDER_THAN_DAYS"), "7"))
	if err != nil || days < 1 {
		problems = append(problems, "OLDER_THAN_DAYS must be a whole number of at least 1")
	}
	cfg.OlderThan = time.Duration(days) * 24 * time.Hour

	cfg.Concurrency, err = strconv.Atoi(cmp.Or(os.Getenv("UPLOAD_CONCURRENCY"), "4"))
	if err != nil || cfg.Concurrency < 1 || cfg.Concurrency > 64 {
		problems = append(problems, "UPLOAD_CONCURRENCY must be a whole number from 1 to 64")
	}

	if endpoint := os.Getenv("S3_ENDPOINT"); endpoint != "" {
		if !strings.Contains(endpoint, "://") {
			endpoint = "https://" + endpoint
		}
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || strings.Trim(parsed.Path, "/") != "" {
			problems = append(problems, "S3_ENDPOINT must be a host such as https://s3.us-west-004.backblazeb2.com, without a path")
		} else {
			cfg.Endpoint, cfg.Secure = parsed.Host, parsed.Scheme == "https"
		}
	}

	switch strings.ToLower(cmp.Or(os.Getenv("S3_BUCKET_LOOKUP"), "auto")) {
	case "auto":
		cfg.BucketLookup = minio.BucketLookupAuto
	case "path":
		cfg.BucketLookup = minio.BucketLookupPath
	case "dns":
		cfg.BucketLookup = minio.BucketLookupDNS
	default:
		problems = append(problems, "S3_BUCKET_LOOKUP must be auto, path or dns")
	}

	if len(problems) > 0 {
		return cfg, errors.New(strings.Join(problems, "; "))
	}
	return cfg, nil
}
