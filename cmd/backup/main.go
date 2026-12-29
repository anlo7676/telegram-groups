// Command backup saves a private compressed dump and optionally verifies it
// by restoring to a fresh, dedicated schema on the verifier's server.
package main

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const scratch = "tg_groups_restore_test"

func dump(ctx context.Context, opts, schema string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "mysqldump", "--defaults-file="+opts, "--single-transaction", "--skip-add-drop-table", "--no-tablespaces", "--skip-comments", "--skip-triggers", "--order-by-primary", "--hex-blob", "--set-gtid-purged=OFF", "--default-character-set=utf8mb4", schema)
	cmd.Stdout = out
	return cmd.Run()
}
func verify(ctx context.Context, opts string, f *os.File, want string) (err error) {
	run := func(ctx context.Context, sql string) error {
		return exec.CommandContext(ctx, "mysql", "--defaults-file="+opts, "-e", sql).Run()
	}
	if err = run(ctx, "CREATE DATABASE "+scratch+" CHARACTER SET utf8mb4"); err != nil {
		return fmt.Errorf("cannot create fresh verification schema: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err = errors.Join(err, run(cleanup, "DROP DATABASE "+scratch))
	}()
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer z.Close()
	cmd := exec.CommandContext(ctx, "mysql", "--defaults-file="+opts, "--binary-mode", "--default-character-set=utf8mb4", scratch)
	cmd.Stdin = z
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("restore failed: %w", err)
	}
	h := sha256.New()
	if err = dump(ctx, opts, scratch, h); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != want {
		return errors.New("restored snapshot differs")
	}
	return nil
}
func backup(ctx context.Context, dir, schema, source, verifier string) (string, error) {
	if schema != "tg_groups" && schema != "telegram-groups" && schema != "tg_groups_test" || !filepath.IsAbs(dir) || !filepath.IsAbs(source) || verifier != "" && !filepath.IsAbs(verifier) {
		return "", errors.New("invalid backup path or schema")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "snapshot-*.partial")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	z := gzip.NewWriter(f)
	if err = dump(ctx, source, schema, io.MultiWriter(z, h)); err != nil {
		return "", err
	}
	if err = z.Close(); err != nil {
		return "", err
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	checksum := fmt.Sprintf("%x", h.Sum(nil))
	if verifier != "" {
		if err = verify(ctx, verifier, f, checksum); err != nil {
			return "", err
		}
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	path := filepath.Join(dir, schema+"-"+time.Now().UTC().Format("20060102T150405.000000000Z")+"-"+checksum+".sql.gz")
	return path, os.Rename(f.Name(), path)
}
func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	path, err := backup(ctx, os.Getenv("BACKUP_DIR"), os.Getenv("BACKUP_SCHEMA"), os.Getenv("BACKUP_CNF"), os.Getenv("VERIFY_CNF"))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(path)
}
