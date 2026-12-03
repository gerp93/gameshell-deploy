package reaper

import (
	"fmt"
	"time"
)

// Droplet, Volume and ReservedIP are the parts of the account listing the
// reaper cares about. CreatedAt stays a string until Plan parses it, so a value
// that cannot be parsed skips that one resource instead of failing the pass.
type Droplet struct {
	ID         string
	Name       string
	Region     string
	CreatedAt  string
	PublicIPv4 string
}

type Volume struct {
	ID         string
	Name       string
	Region     string
	CreatedAt  string
	DropletIDs []string // droplets it is attached to
}

type ReservedIP struct {
	IP        string
	Region    string
	DropletID string // "" when unassigned
}

// Resource types as they appear in log entries.
const (
	TypeDroplet    = "droplet"
	TypeVolume     = "volume"
	TypeReservedIP = "reserved_ip"
	// TypePass marks an entry about the pass itself (aborted, cap hit, ...)
	// rather than one resource.
	TypePass = "pass"
)

// Item is one planned deletion.
type Item struct {
	Type      string
	ID        string // droplet/volume ID, or the IP address
	Name      string // droplet/volume name, or the IP address
	Region    string
	Age       time.Duration
	DropletID string // the reaped droplet it belongs to (volumes and IPs)
	App       string // the allowed app it belongs to, or "unknown"
	Note      string
}

// Skipped is a resource the plan refused to touch, with the reason.
type Skipped struct {
	Item   Item
	Reason string
}

// DropletPlan is one reaped droplet and what hangs off it. Volumes and IPs are
// deleted only after the droplet is gone.
type DropletPlan struct {
	Droplet Item
	// Listing is the droplet as the account listing returned it (its address,
	// for the backup step).
	Listing Droplet
	Volumes []Item
	IPs     []Item
}

// Plan is what one pass intends to do, decided once from one account listing.
type Plan struct {
	Droplets []DropletPlan
	Skipped  []Skipped
}

// BuildPlan picks the droplets older than maxAge and, from the same listing,
// the volumes attached to and the reserved IPs assigned to them. Resources that
// are not attached to a selected droplet are never in the plan, however old.
//
// A volume attached to any droplet that is not being reaped is left alone (it
// is still in use); so is a reserved IP when its droplet is not the reaped one.
func BuildPlan(now time.Time, maxAge time.Duration, droplets []Droplet, volumes []Volume, ips []ReservedIP) Plan {
	var plan Plan
	selected := map[string]int{} // droplet ID -> index in plan.Droplets
	for _, d := range droplets {
		created, err := time.Parse(time.RFC3339, d.CreatedAt)
		if err != nil {
			plan.Skipped = append(plan.Skipped, Skipped{
				Item:   Item{Type: TypeDroplet, ID: d.ID, Name: d.Name, Region: d.Region},
				Reason: fmt.Sprintf("created_at %q cannot be parsed", d.CreatedAt),
			})
			continue
		}
		age := now.Sub(created)
		if age <= maxAge {
			continue
		}
		selected[d.ID] = len(plan.Droplets)
		plan.Droplets = append(plan.Droplets, DropletPlan{
			Droplet: Item{Type: TypeDroplet, ID: d.ID, Name: d.Name, Region: d.Region, Age: age},
		})
	}

	for _, v := range volumes {
		var parent string
		onlyReaped := len(v.DropletIDs) > 0
		for _, id := range v.DropletIDs {
			if _, ok := selected[id]; ok {
				parent = id
			} else {
				onlyReaped = false
			}
		}
		if parent == "" {
			continue // not attached to a reaped droplet
		}
		it := Item{Type: TypeVolume, ID: v.ID, Name: v.Name, Region: v.Region, DropletID: parent}
		if !onlyReaped {
			plan.Skipped = append(plan.Skipped, Skipped{Item: it, Reason: "also attached to a droplet that is not being reaped"})
			continue
		}
		it.Age = plan.Droplets[selected[parent]].Droplet.Age
		if created, err := time.Parse(time.RFC3339, v.CreatedAt); err == nil {
			it.Age = now.Sub(created)
		}
		i := selected[parent]
		plan.Droplets[i].Volumes = append(plan.Droplets[i].Volumes, it)
	}

	for _, ip := range ips {
		i, ok := selected[ip.DropletID]
		if ip.DropletID == "" || !ok {
			continue
		}
		plan.Droplets[i].IPs = append(plan.Droplets[i].IPs, Item{
			Type: TypeReservedIP, ID: ip.IP, Name: ip.IP, Region: ip.Region,
			Age: plan.Droplets[i].Droplet.Age, DropletID: ip.DropletID,
		})
	}
	return plan
}
