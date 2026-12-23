package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// BootStatus is the BootNotification answer configured for one charge point.
type BootStatus struct {
	// Status is Pending or Rejected.
	Status string
	// Boots is how many BootNotifications get Status before the charge point
	// is Accepted; 0 = every one.
	Boots int
}

// bootStatusesValue is the --boot-statuses flag: "cpId=Status[:N],...".
type bootStatusesValue struct{ p *map[string]BootStatus }

func (v bootStatusesValue) String() string {
	if v.p == nil {
		return ""
	}
	parts := make([]string, 0, len(*v.p))
	for id, b := range *v.p {
		e := id + "=" + b.Status
		if b.Boots > 0 {
			e += ":" + strconv.Itoa(b.Boots)
		}
		parts = append(parts, e)
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// Set parses the list. A charge point id is everything before the last "="
// and matched exactly (it is the URL path segment the station dials); the
// status is Pending or Rejected, optionally followed by ":N" (N >= 1) for
// only the first N boots. Empty entries or ids, other statuses or counts and
// ids listed twice are errors.
func (v bootStatusesValue) Set(s string) error {
	out := map[string]BootStatus{}
	if strings.TrimSpace(s) != "" {
		for i, part := range strings.Split(s, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				return fmt.Errorf("entry %d is empty; expected cpId=Pending or cpId=Rejected", i+1)
			}
			eq := strings.LastIndex(part, "=")
			if eq < 0 {
				return fmt.Errorf("entry %d has no \"=\"; expected cpId=Pending or cpId=Rejected", i+1)
			}
			id, val := strings.TrimSpace(part[:eq]), strings.TrimSpace(part[eq+1:])
			if id == "" {
				return fmt.Errorf("entry %d has an empty charge point id", i+1)
			}
			status, count, hasCount := strings.Cut(val, ":")
			if status != "Pending" && status != "Rejected" {
				return fmt.Errorf("entry %d: %q is not Pending or Rejected (optionally :N)", i+1, val)
			}
			b := BootStatus{Status: status}
			if hasCount {
				n, err := strconv.Atoi(count)
				if err != nil || n < 1 {
					return fmt.Errorf("entry %d: %q is not a number of boots of at least 1", i+1, count)
				}
				b.Boots = n
			}
			if _, dup := out[id]; dup {
				return fmt.Errorf("entry %d lists a charge point already listed", i+1)
			}
			out[id] = b
		}
	}
	*v.p = out
	return nil
}
