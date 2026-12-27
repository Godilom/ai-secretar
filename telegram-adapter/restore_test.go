package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineRestoreRejectsPoller(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TELEGRAM_DB", filepath.Join(dir, "telegram.db"))
	t.Setenv("TELEGRAM_BOT_TOKEN", "fixture")
	t.Setenv("TELEGRAM_SERVICE_KEY", strings.Repeat("a", 64))
	t.Setenv("TELEGRAM_PROXY_MODE", "direct")
	if _, err := loadAdapterConfig(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "restore.offline"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadAdapterConfig(); err == nil {
		t.Fatal("polling allowed for restored database")
	}
}
