package deployconf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeployedToRecordOverridesTargetWithoutBeingSaved(t *testing.T) {
	path := writeConf(t, "APP_NAME=g\nHOLOCRON_HOST_PORT=12016\n")
	dir := filepath.Dir(path)

	conf, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if conf.DeployedTo != "" || conf.IsHolocron() || conf.EffectiveTarget() != "digitalocean" {
		t.Fatalf("no record: DeployedTo=%q effective=%q", conf.DeployedTo, conf.EffectiveTarget())
	}

	// The record says holocron while deploy.conf still has the default.
	if err := os.WriteFile(filepath.Join(dir, DeployedToFile), []byte("holocron\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conf, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if conf.DeployedTo != "holocron" || !conf.IsHolocron() || conf.EffectiveTarget() != "holocron" {
		t.Fatalf("record holocron: DeployedTo=%q effective=%q", conf.DeployedTo, conf.EffectiveTarget())
	}
	if conf.Target != "" {
		t.Fatalf("Target must stay deploy.conf's own value, got %q", conf.Target)
	}

	// Saving writes deploy.conf only: the record never leaks into it.
	if err := Save(path, conf); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(path)
	if strings.Contains(string(saved), "holocron\n") || strings.Contains(strings.ToUpper(string(saved)), "DEPLOYED") {
		t.Fatalf("the record leaked into deploy.conf:\n%s", saved)
	}

	// And the other way round: deploy.conf says holocron, the record says it is on DigitalOcean.
	if err := os.WriteFile(path, []byte("APP_NAME=g\nTARGET=holocron\nHOLOCRON_HOST_PORT=12016\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, DeployedToFile), []byte("digitalocean\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	conf, _ = Load(path)
	if conf.IsHolocron() || conf.EffectiveTarget() != "digitalocean" || conf.Target != "holocron" {
		t.Fatalf("record digitalocean: Target=%q effective=%q", conf.Target, conf.EffectiveTarget())
	}
}

func TestDeployedToIgnoresAnythingButTheTwoTargets(t *testing.T) {
	for _, body := range []string{"", "mars\n", "Holocron\n", "holocron extra\n", "\nholocron\n"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, DeployedToFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := ReadDeployedTo(dir); got != "" {
			t.Errorf("record %q read as %q, want none", body, got)
		}
	}
	if got := ReadDeployedTo(t.TempDir()); got != "" {
		t.Errorf("no record read as %q", got)
	}
}
