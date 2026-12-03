package reaper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Cloud is the slice of DigitalOcean the reaper needs. The production
// implementation is Doctl; tests use a fake.
//
// The List methods must return the whole account or an error: a partial listing
// would make the plan wrong (a volume missing from it looks "not attached").
type Cloud interface {
	ListDroplets(ctx context.Context) ([]Droplet, error)
	ListVolumes(ctx context.Context) ([]Volume, error)
	ListReservedIPs(ctx context.Context) ([]ReservedIP, error)
	DeleteDroplet(ctx context.Context, id string) error
	DeleteVolume(ctx context.Context, id string) error
	ReleaseReservedIP(ctx context.Context, ip string) error
}

// RunFunc runs doctl with args and returns its stdout. On failure the error
// carries doctl's own message and never the token.
type RunFunc func(ctx context.Context, args ...string) ([]byte, error)

// Doctl is a Cloud that runs the doctl CLI as a subprocess, the same tool the
// rest of this app uses. doctl reads the API token from DIGITALOCEAN_ACCESS_TOKEN
// in this process's environment, which the subprocess inherits: the token is
// never put in argv (visible in `ps`), never logged and never held here.
//
// doctl pages through the API itself, so a list is the whole account or an
// error; it does not return a first page and stop.
type Doctl struct {
	// Run is the subprocess runner; nil means run `doctl`. Tests replace it.
	Run RunFunc
	// Redact lists strings (the token) to blank out of error text.
	Redact func() []string
}

const commandTimeout = 90 * time.Second

func (d *Doctl) run(ctx context.Context, args ...string) ([]byte, error) {
	if d.Run != nil {
		return d.Run(ctx, args...)
	}
	return execDoctl(ctx, d.redactions(), args...)
}

func (d *Doctl) redactions() []string {
	if d.Redact == nil {
		return nil
	}
	return d.Redact()
}

// execDoctl runs `doctl args...` with the inherited environment. Output is
// requested as JSON by the callers; errors are reported on either stream
// depending on the subcommand, so both are folded into the error text.
func execDoctl(ctx context.Context, redact []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "doctl", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		detail = Sanitize(detail, redact)
		if detail == "" {
			detail = Sanitize(err.Error(), redact)
		}
		return nil, fmt.Errorf("doctl %s: %s", strings.Join(subcommand(args), " "), detail)
	}
	return stdout.Bytes(), nil
}

// subcommand is the leading words of args, enough to say which call failed
// without echoing IDs or anything else.
func subcommand(args []string) []string {
	var out []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") || len(out) == 3 {
			break
		}
		out = append(out, a)
	}
	return out
}

// maxErrorLen bounds error text kept in logs.
const maxErrorLen = 300

// Sanitize removes every secret from s and bounds its length, so it is safe to
// log and to show in the web UI.
func Sanitize(s string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxErrorLen {
		s = s[:maxErrorLen] + "…"
	}
	return s
}

func (d *Doctl) ListDroplets(ctx context.Context) ([]Droplet, error) {
	out, err := d.run(ctx, "compute", "droplet", "list", "--output", "json")
	if err != nil {
		return nil, err
	}
	return parseDroplets(out)
}

func (d *Doctl) ListVolumes(ctx context.Context) ([]Volume, error) {
	out, err := d.run(ctx, "compute", "volume", "list", "--output", "json")
	if err != nil {
		return nil, err
	}
	return parseVolumes(out)
}

func (d *Doctl) ListReservedIPs(ctx context.Context) ([]ReservedIP, error) {
	out, err := d.run(ctx, "compute", "reserved-ip", "list", "--output", "json")
	if err != nil {
		return nil, err
	}
	return parseReservedIPs(out)
}

var (
	numericID = regexp.MustCompile(`^[0-9]+$`)
	uuidID    = regexp.MustCompile(`^[0-9a-fA-F][0-9a-fA-F-]{7,63}$`)
)

// The IDs below come from the account listing, but they are still checked
// before they become argv entries: nothing that looks like a flag goes through.

func (d *Doctl) DeleteDroplet(ctx context.Context, id string) error {
	if !numericID.MatchString(id) {
		return fmt.Errorf("refusing to delete droplet with unexpected id %q", id)
	}
	_, err := d.run(ctx, "compute", "droplet", "delete", id, "--force")
	return err
}

func (d *Doctl) DeleteVolume(ctx context.Context, id string) error {
	if !uuidID.MatchString(id) {
		return fmt.Errorf("refusing to delete volume with unexpected id %q", id)
	}
	_, err := d.run(ctx, "compute", "volume", "delete", id, "--force")
	return err
}

func (d *Doctl) ReleaseReservedIP(ctx context.Context, ip string) error {
	if net.ParseIP(ip) == nil {
		return fmt.Errorf("refusing to release reserved IP with unexpected value %q", ip)
	}
	_, err := d.run(ctx, "compute", "reserved-ip", "delete", ip, "--force")
	return err
}

type region struct {
	Slug string `json:"slug"`
}

func parseDroplets(out []byte) ([]Droplet, error) {
	var raw []struct {
		ID        json.Number `json:"id"`
		Name      string      `json:"name"`
		CreatedAt string      `json:"created_at"`
		Region    region      `json:"region"`
		Networks  struct {
			V4 []struct {
				IPAddress string `json:"ip_address"`
				Type      string `json:"type"`
			} `json:"v4"`
		} `json:"networks"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, errors.New("could not read doctl droplet list output")
	}
	droplets := make([]Droplet, 0, len(raw))
	for _, d := range raw {
		dr := Droplet{ID: d.ID.String(), Name: d.Name, Region: d.Region.Slug, CreatedAt: d.CreatedAt}
		for _, n := range d.Networks.V4 {
			if n.Type == "public" {
				dr.PublicIPv4 = n.IPAddress
				break
			}
		}
		droplets = append(droplets, dr)
	}
	return droplets, nil
}

func parseVolumes(out []byte) ([]Volume, error) {
	var raw []struct {
		ID         string        `json:"id"`
		Name       string        `json:"name"`
		CreatedAt  string        `json:"created_at"`
		Region     region        `json:"region"`
		DropletIDs []json.Number `json:"droplet_ids"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, errors.New("could not read doctl volume list output")
	}
	volumes := make([]Volume, 0, len(raw))
	for _, v := range raw {
		vol := Volume{ID: v.ID, Name: v.Name, Region: v.Region.Slug, CreatedAt: v.CreatedAt}
		for _, id := range v.DropletIDs {
			vol.DropletIDs = append(vol.DropletIDs, id.String())
		}
		volumes = append(volumes, vol)
	}
	return volumes, nil
}

func parseReservedIPs(out []byte) ([]ReservedIP, error) {
	var raw []struct {
		IP      string `json:"ip"`
		Region  region `json:"region"`
		Droplet *struct {
			ID json.Number `json:"id"`
		} `json:"droplet"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, errors.New("could not read doctl reserved-ip list output")
	}
	ips := make([]ReservedIP, 0, len(raw))
	for _, r := range raw {
		ip := ReservedIP{IP: r.IP, Region: r.Region.Slug}
		if r.Droplet != nil {
			ip.DropletID = r.Droplet.ID.String()
		}
		ips = append(ips, ip)
	}
	return ips, nil
}
