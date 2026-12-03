package reaper

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseDoctlJSON(t *testing.T) {
	droplets, err := parseDroplets([]byte(`[{"id":3164444,"name":"game-database","created_at":"2026-01-01T08:00:00Z","region":{"slug":"nyc3","name":"New York 3"},"volume_ids":["v1"]}]`))
	if err != nil || len(droplets) != 1 {
		t.Fatalf("droplets = %+v %v", droplets, err)
	}
	if d := droplets[0]; d.ID != "3164444" || d.Name != "game-database" || d.Region != "nyc3" || d.CreatedAt != "2026-01-01T08:00:00Z" {
		t.Errorf("droplet = %+v", d)
	}
	volumes, err := parseVolumes([]byte(`[{"id":"506f78a4-e098-11e5-ad9f-000f53306ae1","name":"vol","created_at":"2026-01-01T08:00:00Z","region":{"slug":"nyc3"},"droplet_ids":[3164444]},{"id":"b","name":"free","droplet_ids":null}]`))
	if err != nil || len(volumes) != 2 {
		t.Fatalf("volumes = %+v %v", volumes, err)
	}
	if v := volumes[0]; len(v.DropletIDs) != 1 || v.DropletIDs[0] != "3164444" || v.Region != "nyc3" {
		t.Errorf("volume = %+v", v)
	}
	if len(volumes[1].DropletIDs) != 0 {
		t.Errorf("free volume = %+v", volumes[1])
	}
	ips, err := parseReservedIPs([]byte(`[{"ip":"45.55.96.47","region":{"slug":"nyc3"},"droplet":{"id":3164444,"name":"x"}},{"ip":"1.2.3.4","region":{"slug":"nyc3"},"droplet":null}]`))
	if err != nil || len(ips) != 2 {
		t.Fatalf("ips = %+v %v", ips, err)
	}
	if ips[0].DropletID != "3164444" || ips[1].DropletID != "" {
		t.Errorf("ips = %+v", ips)
	}
	// An empty account, and doctl's error object, which must be an error and
	// never an empty-but-successful listing.
	if d, err := parseDroplets([]byte(`[]`)); err != nil || len(d) != 0 {
		t.Errorf("empty = %v %v", d, err)
	}
	if _, err := parseDroplets([]byte(`{"errors":[{"detail":"nope"}]}`)); err == nil {
		t.Error("expected an error for an error object")
	}
	if _, err := parseVolumes([]byte(`not json`)); err == nil {
		t.Error("expected an error for garbage")
	}
}

func TestDoctlArgvAndValidation(t *testing.T) {
	var calls [][]string
	d := &Doctl{Run: func(ctx context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		return []byte(`[]`), nil
	}}
	ctx := context.Background()
	if err := d.DeleteDroplet(ctx, "123"); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteVolume(ctx, "506f78a4-e098-11e5-ad9f-000f53306ae1"); err != nil {
		t.Fatal(err)
	}
	if err := d.ReleaseReservedIP(ctx, "45.55.96.47"); err != nil {
		t.Fatal(err)
	}
	_, _ = d.ListDroplets(ctx)
	_, _ = d.ListVolumes(ctx)
	_, _ = d.ListReservedIPs(ctx)
	want := []string{
		"compute droplet delete 123 --force",
		"compute volume delete 506f78a4-e098-11e5-ad9f-000f53306ae1 --force",
		"compute reserved-ip delete 45.55.96.47 --force",
		"compute droplet list --output json",
		"compute volume list --output json",
		"compute reserved-ip list --output json",
	}
	for i, w := range want {
		if got := strings.Join(calls[i], " "); got != w {
			t.Errorf("call %d = %q, want %q", i, got, w)
		}
	}

	calls = nil
	for _, bad := range []string{"", "--all", "12 3", "../1"} {
		if d.DeleteDroplet(ctx, bad) == nil {
			t.Errorf("droplet id %q accepted", bad)
		}
	}
	for _, bad := range []string{"", "--force", "a b"} {
		if d.DeleteVolume(ctx, bad) == nil {
			t.Errorf("volume id %q accepted", bad)
		}
	}
	for _, bad := range []string{"", "-f", "not-an-ip"} {
		if d.ReleaseReservedIP(ctx, bad) == nil {
			t.Errorf("ip %q accepted", bad)
		}
	}
	if len(calls) != 0 {
		t.Errorf("a rejected id still ran doctl: %v", calls)
	}
}

func TestDoctlListErrorPropagates(t *testing.T) {
	d := &Doctl{Run: func(context.Context, ...string) ([]byte, error) { return nil, errors.New("boom") }}
	if _, err := d.ListDroplets(context.Background()); err == nil {
		t.Error("expected the error")
	}
}

func TestSanitize(t *testing.T) {
	got := Sanitize("bad token "+fakeToken+"\nand   more", []string{fakeToken, ""})
	if strings.Contains(got, fakeToken) || strings.Contains(got, "\n") || !strings.Contains(got, "[redacted]") {
		t.Errorf("got %q", got)
	}
	long := Sanitize(strings.Repeat("x", 1000), nil)
	if len(long) > maxErrorLen+4 {
		t.Errorf("len = %d", len(long))
	}
}
