// SPDX-License-Identifier: AGPL-3.0-or-later

// Package diagnostics checks a Comfyware installation without changing it.
package diagnostics

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/airencracken/comfylib/autobackup"
	"github.com/airencracken/comfylib/svcconfig"
)

// Check reports a redacted outcome for one part of an installation.
type Check struct {
	Name string
	Note string
	OK   bool
}

// Inspect checks the service settings, public URL, and recorded backup status.
// A probe is optional and uses only the configured origin's health endpoint.
func Inspect(ctx context.Context, app string, probe bool) ([]Check, error) {
	switch app {
	case "imvault", "witmoot", "songstead", "folkweave", "tidings":
	default:
		return nil, errors.New("choose imvault, witmoot, songstead, folkweave, or tidings")
	}
	return inspect(ctx, svcconfig.Detect(app, filepath.Join("/var/lib", app)), app, probe), nil
}

func inspect(ctx context.Context, paths svcconfig.Paths, app string, probe bool) []Check {
	prefix := paths.Prefix
	address := prefix + "ADDR"
	if app == "folkweave" {
		address = prefix + "LISTEN"
	}
	baseKey := prefix + "BASE_URL"
	data, dataErr := paths.DataDir(prefix + "DATA_DIR")
	settings, configErr := paths.Settings(address, baseKey, prefix+"BACKUP_INTERVAL", prefix+"BACKUP_KEEP",
		prefix+"BACKUP_MAX_BYTES", prefix+"BACKUP_COPY_MAX_BYTES")
	checks := []Check{}
	if configErr != nil || dataErr != nil {
		return append(checks, Check{"Service settings", "Could not read a consistent service configuration.", false})
	}
	if endpoint := settings[address]; endpoint != "" {
		if _, _, err := net.SplitHostPort(endpoint); err != nil {
			checks = append(checks, Check{"Service settings", address + " is not a host and port.", false})
		}
	}
	if len(checks) == 0 {
		checks = append(checks, Check{"Service settings", "Settings could be read.", true})
	}
	info, err := os.Stat(data)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		checks = append(checks, Check{"Data directory", "The configured data directory could not be read or is not private.", false})
	} else {
		checks = append(checks, Check{"Data directory", "The configured directory is private.", true})
	}
	checks = append(checks, checkOrigin(ctx, settings[baseKey], probe))
	config, err := autobackup.Load(app, data, func(key string) string { return settings[key] })
	if err != nil {
		return append(checks, Check{"Automatic backups", "Backup settings are invalid.", false})
	}
	if config.Interval == 0 {
		return append(checks, Check{"Automatic backups", "Disabled in service settings.", true})
	}
	return append(checks, checkBackups(config))
}

func checkBackups(config autobackup.Config) Check {
	status, err := autobackup.ReadStatus(config)
	verified := status.LastSuccess
	warning := status.Warning(time.Now())
	switch {
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return Check{"Automatic backups", "Could not read the saved backup status.", false}
	case warning != nil:
		return Check{"Automatic backups", strings.Join([]string{warning.Title + ".", warning.Last, warning.Cause, warning.Fix}, " "), false}
	case verified.IsZero():
		return Check{"Automatic backups", "No successful backup is recorded yet.", false}
	default:
		return Check{"Automatic backups", "Last verified " + verified.UTC().Format(time.RFC3339) + ".", true}
	}
}

func checkOrigin(ctx context.Context, raw string, probe bool) Check {
	if raw == "" {
		return Check{"Public URL", "No public URL is configured.", false}
	}
	u, err := url.Parse(raw)
	if err != nil || !isPublicOrigin(u) {
		return Check{"Public URL", "Set a valid HTTP or HTTPS origin.", false}
	}
	if !probe {
		return Check{"Public URL", "The origin is valid. Use --probe to check its health endpoint.", true}
	}
	if probeHealth(ctx, u) {
		return Check{"Public URL", "The health endpoint replied.", true}
	}
	return Check{"Public URL", "The health endpoint did not return a healthy response.", false}
}

func isPublicOrigin(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && u.Opaque == "" && (u.Path == "" || u.Path == "/") &&
		u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func probeHealth(ctx context.Context, u *url.URL) bool {
	u.Path, u.RawPath = "/healthz", ""
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return false
	}
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 33))
	return err == nil && len(body) <= 32 && response.StatusCode == http.StatusOK && strings.TrimSpace(string(body)) == "ok"
}
