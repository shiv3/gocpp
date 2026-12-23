package config

import (
	"fmt"
	"slices"
	"strings"
)

// Lengths of DataTransfer vendorId and messageId (1.6 CiString255Type and
// CiString50Type, 2.x string[0..255] and string[0..50]).
const (
	maxVendorID  = 255
	maxMessageID = 50
)

// dataTransferVendorsValue is the --data-transfer-vendors flag:
// "vendor,vendor=msg+msg,...".
type dataTransferVendorsValue struct{ p *map[string][]string }

func (v dataTransferVendorsValue) String() string {
	if v.p == nil {
		return ""
	}
	parts := make([]string, 0, len(*v.p))
	for vendor, msgs := range *v.p {
		if len(msgs) == 0 {
			parts = append(parts, vendor)
		} else {
			parts = append(parts, vendor+"="+strings.Join(msgs, "+"))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// Set parses the list. An entry is a vendorId, optionally followed by "=" and
// messageIds joined by "+". Ids are kept as written (2.x compares them
// exactly, 1.6 case-insensitively), so two vendors or two messageIds of one
// vendor that differ only in case are refused, as are empty entries, empty or
// too long ids and vendors listed twice.
func (v dataTransferVendorsValue) Set(s string) error {
	out := map[string][]string{}
	seen := map[string]bool{}
	if strings.TrimSpace(s) != "" {
		for i, part := range strings.Split(s, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				return fmt.Errorf("entry %d is empty; expected vendorId or vendorId=messageId+messageId", i+1)
			}
			vendor, list, hasList := strings.Cut(part, "=")
			vendor = strings.TrimSpace(vendor)
			if vendor == "" || len(vendor) > maxVendorID {
				return fmt.Errorf("entry %d: the vendorId must be 1 to %d characters", i+1, maxVendorID)
			}
			if seen[strings.ToLower(vendor)] {
				return fmt.Errorf("entry %d lists a vendorId already listed (1.6 compares them case-insensitively)", i+1)
			}
			seen[strings.ToLower(vendor)] = true
			msgs := []string{}
			if hasList {
				for _, m := range strings.Split(list, "+") {
					m = strings.TrimSpace(m)
					if m == "" || len(m) > maxMessageID {
						return fmt.Errorf("entry %d: a messageId must be 1 to %d characters", i+1, maxMessageID)
					}
					if slices.ContainsFunc(msgs, func(x string) bool { return strings.EqualFold(x, m) }) {
						return fmt.Errorf("entry %d lists a messageId twice (1.6 compares them case-insensitively)", i+1)
					}
					msgs = append(msgs, m)
				}
			}
			out[vendor] = msgs
		}
	}
	*v.p = out
	return nil
}
