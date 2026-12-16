package upstream

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The reference vector was produced by the upstream UA builder with the
// deployed default profile: Android 12, SM-N9006, ChaoXingStudy 6.7.5/10941/314
// and uniqueId 68f184fd763546c1a04ab3a09b3deebb.
func TestDefaultUserAgentMatchesReferenceVector(t *testing.T) {
	got := buildUserAgent(
		defaultHTTPAgent, defaultDeviceModel, defaultPackageName, defaultProductID,
		defaultAppVersion, defaultVersionCode, defaultAPIVersion,
		"68f184fd763546c1a04ab3a09b3deebb",
	)
	if got != referenceDefaultUserAgent {
		t.Fatalf("user agent mismatch:\n got %s\nwant %s", got, referenceDefaultUserAgent)
	}
}

func TestDefaultDeviceStateUsesReferenceProfile(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		CredentialsPath: filepath.Join(dir, "credentials"), KeyPath: filepath.Join(dir, "key"),
		SessionPath: filepath.Join(dir, "session"), DeviceStatePath: filepath.Join(dir, "device-state.json"),
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if c.device.DeviceModel != defaultDeviceModel || len(c.device.UniqueID) != 32 {
		t.Fatalf("device profile=%+v", c.device)
	}
	if !strings.Contains(c.device.UserAgent, "ChaoXingStudy_3_6.7.5_android_phone_10941_314 (@Kalimdor)_"+c.device.UniqueID) {
		t.Fatalf("default UA does not use the default client profile: %s", c.device.UserAgent)
	}
	if c.device.UniqueID != uniqueIDFromUserAgent(c.device.UserAgent) || c.deviceModel() != defaultDeviceModel {
		t.Fatalf("UA and device state disagree: %+v", c.device)
	}
	want := buildUserAgent(defaultHTTPAgent, defaultDeviceModel, defaultPackageName, defaultProductID,
		defaultAppVersion, defaultVersionCode, defaultAPIVersion, c.device.UniqueID)
	if c.device.UserAgent != want {
		t.Fatalf("UA is not derived from the stored unique ID: %s", c.device.UserAgent)
	}
	if !strings.Contains(c.device.UserAgent, "(schild:") {
		t.Fatalf("missing schild segment: %s", c.device.UserAgent)
	}
}

func TestLegacyDeviceStateDerivesFingerprintFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "device-state.json")
	legacy := map[string]any{
		"version":          1,
		"device_code":      base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 64)),
		"android_id":       "8be104e6f0a87a57",
		"media_drm_id":     base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32)),
		"device_unique_id": strings.Repeat("a", 64),
		"user_agent":       referenceDefaultUserAgent,
		"package_name":     "com.chaoxing.mobile",
		"created_at":       time.Now().UTC(),
		"updated_at":       time.Now().UTC(),
	}
	encoded, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{
		CredentialsPath: filepath.Join(dir, "credentials"), KeyPath: filepath.Join(dir, "key"),
		SessionPath: filepath.Join(dir, "session"), DeviceStatePath: path,
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.device.UserAgent != referenceDefaultUserAgent || c.device.DeviceModel != "SM-N9006" ||
		c.device.UniqueID != "68f184fd763546c1a04ab3a09b3deebb" || c.deviceModel() != "SM-N9006" {
		t.Fatalf("legacy state fields not derived: %+v", c.device)
	}
}
