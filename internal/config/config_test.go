package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretsFromEnvironmentAndFiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LIGHTHOUSE_DATA_DIR", dir)
	file := filepath.Join(dir, "smtp_password")
	if err := os.WriteFile(file, []byte("from-the-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(SecretSMTPPassword+"_FILE", file)
	t.Setenv(SecretOIDCClient, " kept as given ")
	c, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Secret(SecretSMTPPassword); got != "from-the-file" {
		t.Fatalf("secret from the file: %q", got)
	}
	if got := c.Secret(SecretOIDCClient); got != " kept as given " {
		t.Fatalf("secret from the variable: %q", got)
	}
	if c.Secret(SecretM365Client) != "" || c.Secret(SecretAccountClient) != "" {
		t.Fatal("secrets nobody gave")
	}
	if (&Config{}).Secret(SecretOIDCClient) != "" {
		t.Fatal("a configuration without secrets must answer empty")
	}

	// Both forms at once, a missing, an empty and an oversized file stop the start with a
	// message that names the variable but never a value.
	t.Setenv(SecretSMTPPassword, "also-direct")
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "both set") || strings.Contains(err.Error(), "also-direct") {
		t.Fatalf("both forms: %v", err)
	}
	t.Setenv(SecretSMTPPassword, "")
	t.Setenv(SecretSMTPPassword+"_FILE", filepath.Join(dir, "missing"))
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), SecretSMTPPassword+"_FILE") {
		t.Fatalf("missing file: %v", err)
	}
	os.WriteFile(file, []byte("\n"), 0o600)
	t.Setenv(SecretSMTPPassword+"_FILE", file)
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Fatalf("empty file: %v", err)
	}
	t.Setenv(SecretSMTPPassword+"_FILE", dir)
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "not a file") {
		t.Fatalf("directory: %v", err)
	}
}
