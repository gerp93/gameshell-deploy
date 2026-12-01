package main

import "testing"

func TestIsLoopback(t *testing.T) {
	loopback := []string{"127.0.0.1:8101", "[::1]:8101", "localhost:8101", "127.0.0.2:80"}
	for _, addr := range loopback {
		if !isLoopback(addr) {
			t.Errorf("%s should be loopback", addr)
		}
	}
	notLoopback := []string{":8101", "0.0.0.0:8101", "[::]:8101", "192.168.1.5:8101", "100.64.0.1:8101", "8101", "", "example.invalid:80"}
	for _, addr := range notLoopback {
		if isLoopback(addr) {
			t.Errorf("%s should not be loopback", addr)
		}
	}
}

func TestSplitLogins(t *testing.T) {
	got := splitLogins(" a@b.c, ,d@e.f ,")
	if len(got) != 2 || got[0] != "a@b.c" || got[1] != "d@e.f" {
		t.Errorf("splitLogins = %q", got)
	}
	if len(splitLogins("")) != 0 {
		t.Errorf("empty input should give no logins")
	}
}

func TestRunRefusesUnsafeSetups(t *testing.T) {
	t.Setenv(envLogins, "")
	t.Setenv(envListen, "")
	t.Setenv(envNonLoopback, "")
	if err := run([]string{"-listen", "127.0.0.1:0"}); err == nil {
		t.Error("run without allowed logins should fail")
	}
	if err := run([]string{"-allowed-logins", "a@b.c", "-listen", "0.0.0.0:0", "-ops-dir", t.TempDir()}); err == nil {
		t.Error("run on a non-loopback address without the opt-in should fail")
	}
}
