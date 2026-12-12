// Package config reads the infrastructure level configuration from the environment.
// Everything an administrator configures during normal operation lives in the
// database and is edited through the user interface instead.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// Config holds the process configuration.
type Config struct {
	Listen         string
	DataDir        string
	KeyDir         string
	TrustedProxies []*net.IPNet
	AllowInsecure  bool // permits http site URLs and non-secure cookies; for development and tests only
	// SourcesAllowPrivate lets plugin sources lie in private networks.
	SourcesAllowPrivate bool
	ResetTOTP           bool // removes the second factor of local accounts at start, for a lost authenticator
	LogLevel            string
	// LoginLog is the file sign-in events are appended to, for tools such as fail2ban; empty is off.
	LoginLog string
	// Secrets are the secrets given by the environment, by the name of their variable. They
	// take precedence over what is stored through the user interface.
	Secrets map[string]string
}

// Secrets that may come from the environment: either as the variable itself or, preferred,
// as "<NAME>_FILE" with the path of a file that holds the value.
const (
	SecretOIDCClient    = "LIGHTHOUSE_OIDC_CLIENT_SECRET"
	SecretSMTPPassword  = "LIGHTHOUSE_SMTP_PASSWORD"
	SecretM365Client    = "LIGHTHOUSE_M365_CLIENT_SECRET"
	SecretAccountClient = "LIGHTHOUSE_MSA_CLIENT_SECRET"
)

var secretNames = []string{SecretOIDCClient, SecretSMTPPassword, SecretM365Client, SecretAccountClient}

// Secret returns a secret given by the environment, or "" when the interface decides.
func (c *Config) Secret(name string) string { return c.Secrets[name] }

// FromEnv builds the configuration and validates it early with precise messages.
func FromEnv() (*Config, error) {
	c := &Config{
		Listen:              env("LIGHTHOUSE_LISTEN", ":8080"),
		DataDir:             env("LIGHTHOUSE_DATA_DIR", "/data"),
		AllowInsecure:       boolEnv("LIGHTHOUSE_ALLOW_INSECURE"),
		SourcesAllowPrivate: boolEnv("LIGHTHOUSE_SOURCES_ALLOW_PRIVATE"),
		ResetTOTP:           boolEnv("LIGHTHOUSE_RESET_TOTP"),
		LogLevel:            strings.ToLower(env("LOG_LEVEL", "info")),
	}
	c.KeyDir = env("LIGHTHOUSE_KEY_DIR", filepath.Join(c.DataDir, "keys"))
	switch v := env("LIGHTHOUSE_LOGIN_LOG", ""); {
	case v == "":
	case filepath.IsAbs(v):
		c.LoginLog = v
	case boolEnv("LIGHTHOUSE_LOGIN_LOG"):
		c.LoginLog = filepath.Join(c.DataDir, "login.log")
	default:
		return nil, fmt.Errorf("LIGHTHOUSE_LOGIN_LOG must be 1 or an absolute file path, not %q", v)
	}
	for _, part := range strings.Split(os.Getenv("LIGHTHOUSE_TRUSTED_PROXIES"), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			if strings.Contains(part, ":") {
				part += "/128"
			} else {
				part += "/32"
			}
		}
		_, network, err := net.ParseCIDR(part)
		if err != nil {
			return nil, fmt.Errorf("LIGHTHOUSE_TRUSTED_PROXIES contains an invalid entry: %q", part)
		}
		c.TrustedProxies = append(c.TrustedProxies, network)
	}
	c.Secrets = map[string]string{}
	for _, name := range secretNames {
		value, err := secretFromEnv(name)
		if err != nil {
			return nil, err
		}
		if value != "" {
			c.Secrets[name] = value
		}
	}
	if err := os.MkdirAll(filepath.Join(c.DataDir, "packages"), 0o750); err != nil {
		return nil, fmt.Errorf("data directory %s is not writable: %w", c.DataDir, err)
	}
	return c, nil
}

// secretFromEnv reads a secret from "<name>_FILE" or from the variable itself. Messages name
// the variable and the file, never the value.
func secretFromEnv(name string) (string, error) {
	direct := os.Getenv(name)
	file := strings.TrimSpace(os.Getenv(name + "_FILE"))
	switch {
	case direct != "" && file != "":
		return "", fmt.Errorf("%s and %s_FILE are both set; use only one", name, name)
	case file == "":
		return direct, nil
	}
	info, err := os.Stat(file)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %s cannot be read: %w", name, file, err)
	}
	if info.IsDir() || info.Size() > 64<<10 {
		return "", fmt.Errorf("%s_FILE: %s is not a file with a secret", name, file)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%s_FILE: %s cannot be read: %w", name, file, err)
	}
	// Editors and "echo" end the file with a line break that is not part of the secret.
	value := strings.TrimRight(string(raw), "\r\n")
	if value == "" {
		return "", fmt.Errorf("%s_FILE: %s is empty", name, file)
	}
	return value, nil
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func boolEnv(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
