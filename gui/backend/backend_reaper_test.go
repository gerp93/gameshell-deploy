package backend

import (
	"context"
	"testing"
	"time"

	"gameshell-deploy-gui/reaper"
)

// emptyCloud is an account with one old droplet and records any delete call.
type emptyCloud struct{ deleted []string }

func (c *emptyCloud) ListDroplets(context.Context) ([]reaper.Droplet, error) {
	return []reaper.Droplet{{ID: "1", Name: "old", CreatedAt: time.Now().Add(-10 * time.Hour).Format(time.RFC3339)}}, nil
}
func (c *emptyCloud) ListVolumes(context.Context) ([]reaper.Volume, error) { return nil, nil }
func (c *emptyCloud) ListReservedIPs(context.Context) ([]reaper.ReservedIP, error) {
	return nil, nil
}
func (c *emptyCloud) DeleteDroplet(_ context.Context, id string) error {
	c.deleted = append(c.deleted, id)
	return nil
}
func (c *emptyCloud) DeleteVolume(_ context.Context, id string) error {
	c.deleted = append(c.deleted, id)
	return nil
}
func (c *emptyCloud) ReleaseReservedIP(_ context.Context, ip string) error {
	c.deleted = append(c.deleted, ip)
	return nil
}

func TestReaperOnlyInWebMode(t *testing.T) {
	cloud := &emptyCloud{}
	r := reaper.New(reaper.Options{
		Config:    reaper.Config{Mode: reaper.ModeReport, Interval: time.Hour, MaxAge: 3 * time.Hour},
		Cloud:     cloud,
		Sink:      &reaper.Sink{},
		LookupEnv: func(string) string { return "x" },
	})

	// The desktop app: even handed a reaper, it reports and runs nothing.
	desktop := New(Options{Reaper: r})
	if got := desktop.GetReaperStatus(); got.Enabled {
		t.Errorf("desktop status = %+v", got)
	}
	if _, err := desktop.RunReaperNow(); err == nil {
		t.Error("desktop RunReaperNow should be refused")
	}

	// A web server with no reaper.
	app, _ := webApp(t, nil)
	if got := app.GetReaperStatus(); got.Enabled {
		t.Errorf("no reaper = %+v", got)
	}
	if _, err := app.RunReaperNow(); err == nil {
		t.Error("RunReaperNow without a reaper should be refused")
	}

	// A web server with one: report mode lists and deletes nothing.
	app.opts.Reaper = r
	st, err := app.RunReaperNow()
	if err != nil {
		t.Fatal(err)
	}
	if !st.Enabled || st.Mode != "report" || st.LastPass == nil || len(st.LastPass.Entries) != 1 || st.LastPass.Entries[0].Outcome != reaper.OutcomeWouldDelete {
		t.Errorf("status = %+v", st)
	}
	if len(cloud.deleted) != 0 {
		t.Errorf("report mode deleted %v", cloud.deleted)
	}
}
