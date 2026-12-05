package reaper

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gameshell-deploy-gui/allowlist"
)

// UnknownApp labels a droplet that is not the database droplet of an allowed app.
const UnknownApp = "unknown"

// AppOf names the allowed app a droplet belongs to: create.sh names the database
// droplet "<app>-database" and sets nothing else that identifies it (no tags), so
// that is all there is to go on. Anything else, including a name for an app that
// is not on the list, is UnknownApp.
func AppOf(dropletName string, allowed *allowlist.List) string {
	if app, ok := strings.CutSuffix(dropletName, "-database"); ok && allowed.Allows(app) {
		return app
	}
	return UnknownApp
}

// ErrBusy is returned when a pass is already running.
var ErrBusy = errors.New("a reaper pass is already running")

// ErrOff is returned by RunNow when the reaper is switched off.
var ErrOff = errors.New("the reaper is off (GAMESHELL_DEPLOY_REAPER=off)")

// Options configures a Reaper. Config, Cloud and Sink are required.
type Options struct {
	Config Config
	Cloud  Cloud
	Sink   *Sink
	Logger *log.Logger
	// LookupEnv reads the process environment (os.Getenv in production); used
	// to see whether the API token is present and to redact it from errors.
	LookupEnv func(string) string
	// Warnings are config fallbacks to put in the status and the log.
	Warnings []string
	// Allowed is the allowed-apps list, used to name the app each droplet belongs
	// to. A nil list makes every droplet "unknown".
	Allowed *allowlist.List
	// Backup takes the database backup that must exist before an allowed app's
	// database droplet is deleted. Nil means such droplets are never deleted.
	Backup Backuper

	// Now, StartDelay, PollEvery and GoneTimeout exist for tests; zero values
	// mean time.Now, 1 minute, 5 seconds and 5 minutes.
	Now         func() time.Time
	StartDelay  time.Duration
	PollEvery   time.Duration
	GoneTimeout time.Duration
}

// Reaper runs passes, on a schedule (Start) or on demand (RunNow), never two at
// once.
type Reaper struct {
	opts   Options
	passMu sync.Mutex // held for the length of a pass

	mu      sync.Mutex // guards the fields below
	last    *PassResult
	lastRun time.Time
	next    time.Time
	running bool
}

// New returns a Reaper.
func New(opts Options) *Reaper {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.LookupEnv == nil {
		opts.LookupEnv = func(string) string { return "" }
	}
	if opts.StartDelay <= 0 {
		opts.StartDelay = time.Minute
	}
	if opts.PollEvery <= 0 {
		opts.PollEvery = 5 * time.Second
	}
	if opts.GoneTimeout <= 0 {
		opts.GoneTimeout = 5 * time.Minute
	}
	return &Reaper{opts: opts}
}

// PassResult is the outcome of the most recent pass.
type PassResult struct {
	Time    string  `json:"time"`
	Mode    string  `json:"mode"`
	Summary string  `json:"summary"`
	Entries []Entry `json:"entries"`
}

// Status is what the web UI shows.
type Status struct {
	// Enabled is true when a reaper exists at all (the web server); the desktop
	// app reports false and its UI shows nothing.
	Enabled      bool        `json:"enabled"`
	Mode         string      `json:"mode"`
	Interval     string      `json:"interval"`
	MaxAge       string      `json:"maxAge"`
	TokenPresent bool        `json:"tokenPresent"`
	Running      bool        `json:"running"`
	LastRun      string      `json:"lastRun"`
	NextRun      string      `json:"nextRun"`
	LastPass     *PassResult `json:"lastPass"`
	Recent       []Entry     `json:"recent"`
	Warnings     []string    `json:"warnings"`
	// Refusals are the newest requests the allowed-apps list turned away.
	Refusals []Entry `json:"refusals"`
	// AllowedApps is the list in force.
	AllowedApps []string `json:"allowedApps"`
	// BackupFailures is how many droplets the last pass kept because their
	// database could not be backed up.
	BackupFailures int `json:"backupFailures"`
}

const recentEntries = 30

// Status reports the reaper's state and the newest log entries.
func (r *Reaper) Status() Status {
	r.mu.Lock()
	st := Status{
		Enabled:      true,
		Mode:         string(r.opts.Config.Mode),
		Interval:     r.opts.Config.Interval.String(),
		MaxAge:       r.opts.Config.MaxAge.String(),
		TokenPresent: r.opts.LookupEnv(EnvToken) != "",
		Running:      r.running,
		LastPass:     r.last,
		Warnings:     append([]string{}, r.opts.Warnings...),
	}
	if !r.lastRun.IsZero() {
		st.LastRun = r.lastRun.UTC().Format(time.RFC3339)
	}
	if !r.next.IsZero() && r.opts.Config.Mode != ModeOff {
		st.NextRun = r.next.UTC().Format(time.RFC3339)
	}
	r.mu.Unlock()
	st.Recent = r.opts.Sink.RecentWhere(recentEntries, func(e Entry) bool { return !IsRefusal(e) })
	st.Refusals = r.opts.Sink.RecentWhere(recentEntries, IsRefusal)
	if st.Recent == nil {
		st.Recent = []Entry{}
	}
	if st.Refusals == nil {
		st.Refusals = []Entry{}
	}
	st.AllowedApps = r.opts.Allowed.Names()
	if st.LastPass != nil {
		for _, e := range st.LastPass.Entries {
			if e.Outcome == OutcomeBackupFailed {
				st.BackupFailures++
			}
		}
	}
	return st
}

// Start runs passes until ctx is done: one after StartDelay, then one every
// Config.Interval. It returns at once (and runs nothing) when the mode is off.
// Call it in a goroutine.
func (r *Reaper) Start(ctx context.Context) {
	for _, w := range r.opts.Warnings {
		r.logf("WARNING: %s", w)
	}
	cfg := r.opts.Config
	if cfg.Mode == ModeOff {
		r.logf("off (%s=off): no passes will run", EnvMode)
		return
	}
	r.logf("mode %s: every %s, deleting droplets older than %s (and the volumes and reserved IPs attached to them)", cfg.Mode, cfg.Interval, cfg.MaxAge)
	delay := r.opts.StartDelay
	for {
		r.setNext(r.opts.Now().Add(delay))
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if err := r.Pass(ctx); err != nil && !errors.Is(err, ErrBusy) {
			r.logf("pass error: %v", err)
		}
		delay = cfg.Interval
	}
}

// RunNow runs one pass immediately, in the configured mode. It is the manual
// version of the scheduled pass and obeys the same mode, cap and checks.
func (r *Reaper) RunNow(ctx context.Context) error {
	if r.opts.Config.Mode == ModeOff {
		return ErrOff
	}
	return r.Pass(ctx)
}

func (r *Reaper) setNext(t time.Time) {
	r.mu.Lock()
	r.next = t
	r.mu.Unlock()
}

func (r *Reaper) logf(format string, args ...any) {
	if r.opts.Logger != nil {
		r.opts.Logger.Printf("reaper: "+format, args...)
	}
}

// secrets are the strings to keep out of anything logged.
func (r *Reaper) secrets() []string {
	return []string{r.opts.LookupEnv(EnvToken)}
}

func formatAge(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	m := int(d.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

// pass carries one pass's bookkeeping.
type pass struct {
	r       *Reaper
	mode    Mode
	started time.Time
	entries []Entry
}

func (p *pass) record(it Item, outcome, errText string) {
	e := Entry{
		Time:    p.r.opts.Now().UTC().Format(time.RFC3339),
		Mode:    string(p.mode),
		Type:    it.Type,
		Name:    it.Name,
		ID:      it.ID,
		Age:     formatAge(it.Age),
		Region:  it.Region,
		Outcome: outcome,
		Error:   Sanitize(errText, p.r.secrets()),
		Droplet: it.DropletID,
		App:     it.App,
		Note:    Sanitize(it.Note, p.r.secrets()),
	}
	p.entries = append(p.entries, e)
	p.r.opts.Sink.Write(e)
}

// event records a pass-level entry.
func (p *pass) event(outcome, text string) {
	p.record(Item{Type: TypePass}, outcome, text)
}

// Pass runs one pass: list the account, plan, and (in delete mode) delete. It
// returns ErrBusy if another pass is running. Problems with the cloud are
// logged and end the pass without deleting anything; they are not returned.
func (r *Reaper) Pass(ctx context.Context) error {
	if !r.passMu.TryLock() {
		return ErrBusy
	}
	defer r.passMu.Unlock()

	p := &pass{r: r, mode: r.opts.Config.Mode, started: r.opts.Now()}
	r.mu.Lock()
	r.running = true
	r.mu.Unlock()
	summary := p.run(ctx)
	r.logf("pass finished: %s", summary)
	r.mu.Lock()
	r.running = false
	r.lastRun = p.started
	r.last = &PassResult{
		Time:    p.started.UTC().Format(time.RFC3339),
		Mode:    string(p.mode),
		Summary: summary,
		Entries: append([]Entry{}, p.entries...),
	}
	r.mu.Unlock()
	return nil
}

func (p *pass) run(ctx context.Context) string {
	r := p.r
	if r.opts.LookupEnv(EnvToken) == "" {
		p.event(OutcomeSkipped, EnvToken+" is not set: no pass without an API token")
		return "skipped: no " + EnvToken
	}

	cloud := r.opts.Cloud
	droplets, err := cloud.ListDroplets(ctx)
	if err != nil {
		return p.abort("listing droplets", err)
	}
	volumes, err := cloud.ListVolumes(ctx)
	if err != nil {
		return p.abort("listing volumes", err)
	}
	ips, err := cloud.ListReservedIPs(ctx)
	if err != nil {
		return p.abort("listing reserved IPs", err)
	}

	plan := BuildPlan(r.opts.Now(), r.opts.Config.MaxAge, droplets, volumes, ips)
	for _, s := range plan.Skipped {
		p.record(s.Item, OutcomeSkipped, s.Reason)
	}
	byID := map[string]Droplet{}
	for _, d := range droplets {
		byID[d.ID] = d
	}
	for i := range plan.Droplets {
		p.label(&plan.Droplets[i], byID[plan.Droplets[i].Droplet.ID])
	}
	if len(plan.Droplets) == 0 {
		return fmt.Sprintf("nothing older than %s (%d droplets checked)", r.opts.Config.MaxAge, len(droplets))
	}

	if len(plan.Droplets) > MaxDropletsPerPass {
		msg := fmt.Sprintf("cap hit: %d droplets are older than %s but at most %d may be reaped in one pass; deleting NOTHING", len(plan.Droplets), r.opts.Config.MaxAge, MaxDropletsPerPass)
		r.logf("WARNING: %s", msg)
		p.event(OutcomeSkipped, msg)
		for _, dp := range plan.Droplets {
			if p.mode == ModeDelete {
				p.forEach(dp, OutcomeSkipped, "cap hit")
			} else {
				p.forEach(dp, OutcomeWouldDelete, "")
			}
		}
		return msg
	}

	deleted := 0
	for _, dp := range plan.Droplets {
		if p.mode != ModeDelete {
			p.forEach(dp, OutcomeWouldDelete, "")
			continue
		}
		if p.reap(ctx, dp) {
			deleted++
		}
	}
	if p.mode != ModeDelete {
		return fmt.Sprintf("report only: %d droplets would be deleted", len(plan.Droplets))
	}
	return fmt.Sprintf("deleted %d of %d droplets", deleted, len(plan.Droplets))
}

// label names the app each item of dp belongs to and, for an allowed app's
// database droplet, adds what the backup step would do (report mode) or says
// that none is taken (unknown app).
func (p *pass) label(dp *DropletPlan, d Droplet) {
	app := AppOf(dp.Droplet.Name, p.r.opts.Allowed)
	dp.Listing = d
	dp.Droplet.App = app
	for i := range dp.Volumes {
		dp.Volumes[i].App = app
	}
	for i := range dp.IPs {
		dp.IPs[i].App = app
	}
	if app == UnknownApp {
		dp.Droplet.Note = "no backup: unknown app"
		return
	}
	if p.mode == ModeDelete {
		return
	}
	switch {
	case p.r.opts.Backup == nil:
		dp.Droplet.Note = "backup would FAIL (no backup is configured), so this droplet would be skipped"
	default:
		where, err := p.r.opts.Backup.Check(app)
		if err != nil {
			dp.Droplet.Note = "backup would FAIL (" + err.Error() + "), so this droplet would be skipped; target " + where
		} else {
			dp.Droplet.Note = "a database backup would be taken first, to " + where
		}
	}
}

func (p *pass) abort(what string, err error) string {
	msg := fmt.Sprintf("aborted, nothing deleted: %s failed: %s", what, Sanitize(err.Error(), p.r.secrets()))
	p.event(OutcomeFailed, msg)
	return msg
}

// forEach records outcome for a droplet and everything planned under it.
func (p *pass) forEach(dp DropletPlan, outcome, reason string) {
	p.record(dp.Droplet, outcome, reason)
	for _, v := range dp.Volumes {
		p.record(v, outcome, reason)
	}
	for _, ip := range dp.IPs {
		p.record(ip, outcome, reason)
	}
}

// children records outcome for a droplet's volumes and IPs only.
func (p *pass) children(dp DropletPlan, outcome, reason string) {
	for _, v := range dp.Volumes {
		p.record(v, outcome, reason)
	}
	for _, ip := range dp.IPs {
		p.record(ip, outcome, reason)
	}
}

// reap deletes one droplet, waits for it to be gone, then deletes its volumes
// and releases its reserved IPs. It reports whether the droplet was deleted.
// Nothing hanging off a droplet is touched unless the droplet is confirmed gone.
func (p *pass) reap(ctx context.Context, dp DropletPlan) bool {
	cloud := p.r.opts.Cloud
	if !p.backUp(ctx, dp) {
		return false
	}
	if err := cloud.DeleteDroplet(ctx, dp.Droplet.ID); err != nil {
		p.record(dp.Droplet, OutcomeFailed, err.Error())
		p.children(dp, OutcomeSkipped, "its droplet was not deleted")
		return false
	}
	p.record(dp.Droplet, OutcomeDeleted, "")
	if len(dp.Volumes)+len(dp.IPs) == 0 {
		return true
	}

	if err := p.waitGone(ctx, dp.Droplet.ID); err != nil {
		p.children(dp, OutcomeFailed, "not deleted: "+err.Error())
		return true
	}

	// Re-read the account now the droplet is gone, so a volume or IP is only
	// deleted if it is detached (or assigned to nothing else) right now.
	if len(dp.Volumes) > 0 {
		current, err := cloud.ListVolumes(ctx)
		if err != nil {
			for _, v := range dp.Volumes {
				p.record(v, OutcomeFailed, "not deleted: could not confirm it is detached: "+err.Error())
			}
		} else {
			byID := map[string]Volume{}
			for _, v := range current {
				byID[v.ID] = v
			}
			for _, v := range dp.Volumes {
				now, ok := byID[v.ID]
				switch {
				case !ok:
					p.record(v, OutcomeSkipped, "no longer in the account")
				case len(now.DropletIDs) > 0:
					p.record(v, OutcomeSkipped, "still attached to a droplet")
				default:
					if err := cloud.DeleteVolume(ctx, v.ID); err != nil {
						p.record(v, OutcomeFailed, err.Error())
					} else {
						p.record(v, OutcomeDeleted, "")
					}
				}
			}
		}
	}

	if len(dp.IPs) > 0 {
		current, err := cloud.ListReservedIPs(ctx)
		if err != nil {
			for _, ip := range dp.IPs {
				p.record(ip, OutcomeFailed, "not released: could not confirm its assignment: "+err.Error())
			}
		} else {
			byIP := map[string]ReservedIP{}
			for _, ip := range current {
				byIP[ip.IP] = ip
			}
			for _, ip := range dp.IPs {
				now, ok := byIP[ip.ID]
				switch {
				case !ok:
					p.record(ip, OutcomeSkipped, "no longer in the account")
				case now.DropletID != "" && now.DropletID != dp.Droplet.ID:
					p.record(ip, OutcomeSkipped, "now assigned to a different droplet")
				default:
					if err := cloud.ReleaseReservedIP(ctx, ip.ID); err != nil {
						p.record(ip, OutcomeFailed, err.Error())
					} else {
						p.record(ip, OutcomeDeleted, "")
					}
				}
			}
		}
	}
	return true
}

// backUp takes the database backup an allowed app's droplet needs before it is
// deleted, and reports whether deleting may go ahead. Droplets of unknown apps
// have no database to back up. When the backup fails, the droplet and everything
// attached to it are left alone and the failure is logged as backup-failed; the
// next pass tries again.
func (p *pass) backUp(ctx context.Context, dp DropletPlan) bool {
	if dp.Droplet.App == UnknownApp {
		return true
	}
	fail := func(reason string) bool {
		msg := "NOT DELETED: " + reason
		p.record(dp.Droplet, OutcomeBackupFailed, msg)
		p.r.logf("WARNING: backup of %s (%s) failed, droplet left in place: %s", dp.Droplet.Name, dp.Droplet.ID, Sanitize(reason, p.r.secrets()))
		p.children(dp, OutcomeSkipped, "its droplet was not deleted (backup failed)")
		return false
	}
	if p.r.opts.Backup == nil {
		return fail("no backup is configured")
	}
	res, err := p.r.opts.Backup.Backup(ctx, dp.Droplet.App, dp.Listing)
	if err != nil {
		return fail(err.Error())
	}
	it := dp.Droplet
	it.Type = TypeBackup
	it.Name = filepath.Base(res.Paths[0])
	it.Note = fmt.Sprintf("%s (%d bytes encrypted, %d bytes of SQL)", strings.Join(res.Paths, " and "), res.Bytes, res.DumpBytes)
	it.DropletID = dp.Droplet.ID
	p.record(it, OutcomeBackedUp, "")
	return true
}

// waitGone polls the droplet listing until id is no longer in it.
func (p *pass) waitGone(ctx context.Context, id string) error {
	deadline := time.Now().Add(p.r.opts.GoneTimeout)
	var lastErr error
	for {
		droplets, err := p.r.opts.Cloud.ListDroplets(ctx)
		if err == nil {
			gone := true
			for _, d := range droplets {
				if d.ID == id {
					gone = false
					break
				}
			}
			if gone {
				return nil
			}
			lastErr = nil
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("could not confirm the droplet is gone: %v", lastErr)
			}
			return fmt.Errorf("the droplet was still listed after %s", p.r.opts.GoneTimeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(p.r.opts.PollEvery):
		}
	}
}
