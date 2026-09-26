package orchestrator

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/pinchtab/pinchtab/internal/config"
)

// Every spawned bridge reads the file this writes, so the operator's log level has
// to survive the write. This is the orchestrator half of the chain — the child
// bridge's half, that it resolves the level it reads, lives in cmd/pinchtab.
func TestWriteChildConfigCarriesTheLogLevel(t *testing.T) {
	stateDir := t.TempDir()
	o := fakeOrch(&config.RuntimeConfig{
		Port:           "9867",
		DefaultBrowser: config.BrowserChrome,
		LogLevel:       "warn",
	})

	path, err := o.writeChildConfig(nil, "9999", 12345, "/tmp/profile", stateDir, true, nil, nil)
	if err != nil {
		t.Fatalf("write child config: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"logLevel": "warn"`) {
		t.Fatalf("child config on disk does not carry the level, so the spawned bridge cannot read it:\n%s", raw)
	}
}

// An unset level must not write a value, or a child inherits a level the operator
// never chose and the bridge can no longer tell "unset" from "configured info".
func TestWriteChildConfigOmitsAnUnsetLogLevel(t *testing.T) {
	stateDir := t.TempDir()
	o := fakeOrch(&config.RuntimeConfig{
		Port:           "9867",
		DefaultBrowser: config.BrowserChrome,
	})

	path, err := o.writeChildConfig(nil, "9999", 12345, "/tmp/profile", stateDir, true, nil, nil)
	if err != nil {
		t.Fatalf("write child config: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "logLevel") {
		t.Fatalf("child config carries a logLevel key with none configured:\n%s", raw)
	}
}

func TestChildConfigCarriesTheStateKeyInAnOwnerOnlyFile(t *testing.T) {
	t.Setenv(config.StateEncryptionKeyEnv, "")
	o := fakeOrch(&config.RuntimeConfig{
		Port:               "9867",
		DefaultBrowser:     config.BrowserChrome,
		StateEncryptionKey: "from-config",
	})

	launched, err := o.writeChildConfig(nil, "9999", 12345, "/tmp/profile", t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatalf("write child config: %v", err)
	}
	attached, err := o.writeAttachChildConfig("9998", config.BrowserChrome, t.TempDir())
	if err != nil {
		t.Fatalf("write attach child config: %v", err)
	}
	for _, path := range []string{launched, attached} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s mode = %o, want 600 now that it carries a secret", path, mode)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var fc config.FileConfig
		if err := json.Unmarshal(raw, &fc); err != nil {
			t.Fatal(err)
		}
		if fc.Security.StateEncryptionKey == nil || *fc.Security.StateEncryptionKey != "from-config" {
			t.Errorf("%s does not carry the state key, so the child refuses encrypt:true", path)
		}
	}
}

func TestChildEnvPassesTheStateKeyButNoOtherParentSetting(t *testing.T) {
	t.Setenv(config.StateEncryptionKeyEnv, "from-env")
	t.Setenv("PINCHTAB_BIND", "0.0.0.0")
	o := fakeOrch(&config.RuntimeConfig{Port: "9867", DefaultBrowser: config.BrowserChrome})

	env := o.childEnv("9999", "/tmp/child.json")

	if !slices.Contains(env, config.StateEncryptionKeyEnv+"=from-env") {
		t.Errorf("child env lacks %s, so an env-supplied key never reaches the bridge serving /state", config.StateEncryptionKeyEnv)
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "PINCHTAB_BIND=") {
			t.Errorf("child env inherited %s; only the child config should configure the bridge", kv)
		}
	}

	path, err := o.writeChildConfig(nil, "9999", 12345, "/tmp/profile", t.TempDir(), true, nil, nil)
	if err != nil {
		t.Fatalf("write child config: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "from-env") {
		t.Errorf("an env-supplied state key was written to the child config on disk")
	}
}

func TestChildEnvOmitsTheStateKeyWhenUnset(t *testing.T) {
	t.Setenv(config.StateEncryptionKeyEnv, "")
	o := fakeOrch(&config.RuntimeConfig{Port: "9867", DefaultBrowser: config.BrowserChrome})

	for _, kv := range o.childEnv("9999", "/tmp/child.json") {
		if strings.HasPrefix(kv, config.StateEncryptionKeyEnv+"=") {
			t.Errorf("child env carries %q with no key set", kv)
		}
	}
}
