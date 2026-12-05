package allowlist

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func none(string) string { return "" }

// shippedDir is the repo root (the scripts folder), two levels above this package.
func shippedDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestShippedListIsExactlyTheThreeApps(t *testing.T) {
	l, err := Load(shippedDir(t), none)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"card-judge", "timeline-trivia", "track-timeline"}
	if !reflect.DeepEqual(l.Names(), want) {
		t.Errorf("shipped list = %v, want %v", l.Names(), want)
	}
}

// oddNames are what an attacker (or a typo) might send.
var oddNames = []string{
	"", " ", "card-judge ", " card-judge", "Card-Judge", "CARD-JUDGE", "card_judge",
	"card-judge\n", "card-judge\nevil", "card-judge,evil", "card-judge evil",
	"../card-judge", "card-judge/..", "card-judge/x", `card-judge\x`, "./card-judge",
	"card-judge\x00", "card-judge%00", "-card-judge", "card-*", "*", "evil", "..", ".",
	"card-judge.", "card‐judge", // the last has a Unicode hyphen
}

func TestAllowsIsExact(t *testing.T) {
	l := New("card-judge", "timeline-trivia", "track-timeline")
	for _, ok := range []string{"card-judge", "timeline-trivia", "track-timeline"} {
		if !l.Allows(ok) || l.Check(ok) != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range oddNames {
		if l.Allows(bad) {
			t.Errorf("%q allowed", bad)
		}
		if err := l.Check(bad); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("Check(%q) = %v", bad, err)
		}
	}
}

func TestEnvOverridesFile(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "templates"), 0o755)
	os.WriteFile(filepath.Join(dir, FileRel), []byte("# c\nfile-app # trailing\n\nsecond-app\r\n"), 0o644)

	l, err := Load(dir, none)
	if err != nil || !reflect.DeepEqual(l.Names(), []string{"file-app", "second-app"}) {
		t.Fatalf("file list = %v %v", l.Names(), err)
	}
	l, err = Load(dir, func(k string) string {
		if k == Env {
			return " one, two three\nfour "
		}
		return ""
	})
	if err != nil || !reflect.DeepEqual(l.Names(), []string{"four", "one", "three", "two"}) || l.Allows("file-app") {
		t.Errorf("env list = %v %v", l.Names(), err)
	}
}

func TestMissingOrGarbledListRefusesEverything(t *testing.T) {
	l, err := Load(t.TempDir(), none)
	if err == nil {
		t.Error("missing file should be an error")
	}
	if l == nil || l.Allows("card-judge") || len(l.Names()) != 0 {
		t.Errorf("missing list = %v", l.Names())
	}
	g := parse("Bad Name\n../x\n-x\nUPPER\n\x00", "t")
	if len(g.Names()) != 0 {
		t.Errorf("garbage entries were kept: %v", g.Names())
	}
	var nilList *List
	if nilList.Allows("card-judge") || len(nilList.Names()) != 0 {
		t.Error("nil list should refuse")
	}
}

// The scripts and this package read one list; they must agree on every name,
// including the odd ones. Needs bash, so it is skipped where there is none.
func TestBashHelperAgrees(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	ops := shippedDir(t)
	l, err := Load(ops, none)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(env []string, name string) bool {
		cmd := exec.Command(bash, "-c", `source "$OPS_DIR/templates/allowlist.sh"; gsd_require_allowed_app "$GSD_TEST_NAME"`)
		// The name travels in the environment: a command line can lose a newline.
		cmd.Env = append(os.Environ(), append([]string{"OPS_DIR=" + filepath.ToSlash(ops), "GSD_TEST_NAME=" + name}, env...)...)
		return cmd.Run() == nil
	}
	if ask(nil, "card-judge") != true {
		t.Skip("bash on this machine cannot run the helper")
	}
	for _, name := range append([]string{"card-judge", "timeline-trivia", "track-timeline", "other-app"}, oddNames...) {
		if got, want := ask(nil, name), l.Allows(name); got != want {
			t.Errorf("bash says %v, Go says %v for %q", got, want, name)
		}
	}
	// The env override applies to both.
	env := []string{Env + "=evil, track-timeline"}
	ol, _ := Load(ops, func(k string) string {
		if k == Env {
			return "evil, track-timeline"
		}
		return ""
	})
	for _, name := range []string{"evil", "track-timeline", "card-judge", "Evil"} {
		if got, want := ask(env, name), ol.Allows(name); got != want {
			t.Errorf("env: bash says %v, Go says %v for %q", got, want, name)
		}
	}
	if strings.Contains(strings.Join(ol.Names(), ","), "card-judge") {
		t.Error("env should replace the file")
	}
}

// The scripts refuse an app that is not on the list before they do anything.
// They run here in a scratch copy with git, doctl, ssh and gpg replaced by stubs
// that fail and leave a marker, so a regression could not reach a real
// account; only refused names are run, never an allowed one.
func TestScriptsRefuseBeforeDoingAnything(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	root := shippedDir(t)
	ops := t.TempDir()
	for _, f := range []string{"create.sh", "delete.sh", "redeploy.sh", "funnel.sh", "lib/common.sh", "lib/backup.sh", "lib/git.sh", "templates/allowlist.sh", "templates/allowed-apps"} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(ops, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(dst), 0o755)
		if err := os.WriteFile(dst, []byte(strings.ReplaceAll(string(data), "\r\n", "\n")), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stubs := t.TempDir()
	marker := filepath.Join(t.TempDir(), "tool-was-run")
	for _, tool := range []string{"git", "doctl", "ssh", "scp", "gpg", "ssh-keygen", "ssh-add", "tailscale", "docker", "curl"} {
		body := "#!/bin/sh\necho " + tool + " >> '" + filepath.ToSlash(marker) + "'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(stubs, tool), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	games := t.TempDir()
	run := func(script string, args ...string) (string, error) {
		cmd := exec.Command(bash, append([]string{filepath.ToSlash(filepath.Join(ops, script))}, args...)...)
		cmd.Env = append(os.Environ(),
			"PATH="+filepath.ToSlash(stubs)+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GAMESHELL_DEPLOY_GAMES_DIR="+filepath.ToSlash(games),
			"GAMESHELL_DEPLOY_ALLOWED_APPS=",
		)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// Make sure the stubs really are what the scripts would find.
	probe := exec.Command(bash, "-c", "command -v doctl; command -v git")
	probe.Env = append(os.Environ(), "PATH="+filepath.ToSlash(stubs)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := probe.Output(); err != nil || strings.Count(string(out), "/") == 0 || strings.Contains(string(out), "Program Files") || strings.Contains(string(out), "WinGet") {
		t.Skipf("the stubs are not first on this machine's PATH, so the refusal cannot be tested safely here (%q)", out)
	}

	for _, name := range []string{"evil", "Card-Judge", "../card-judge"} {
		for _, tc := range [][]string{
			{"create.sh", name},
			{"create.sh", name, "--list-tiers"},
			{"delete.sh", name},
			{"delete.sh", name, "--backup=no"},
			{"redeploy.sh", name},
			{"redeploy.sh", name, "--check"},
			{"funnel.sh", name, "status"},
		} {
			out, err := run(tc[0], tc[1:]...)
			if err == nil {
				t.Errorf("%v succeeded", tc)
			}
			if !strings.Contains(out, "Refusing") {
				t.Errorf("%v did not refuse:\n%s", tc, out)
			}
		}
	}
	if _, err := os.Stat(marker); err == nil {
		data, _ := os.ReadFile(marker)
		t.Errorf("a refused script ran tools first: %s", data)
	}
}
