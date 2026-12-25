package actionset

import (
	"testing"

	"github.com/shiv3/gocpp/core/ocppj"
)

func TestKnown(t *testing.T) {
	cases := []struct {
		v      ocppj.Version
		action string
		want   bool
	}{
		{ocppj.V16, "DataTransfer", true},
		{ocppj.V16, "SignCertificate", true}, // 1.6 security extension
		{ocppj.V16, "TransactionEvent", false},
		{ocppj.V16, "", false},
		{ocppj.V201, "TransactionEvent", true},
		{ocppj.V201, "StartTransaction", false},
		{ocppj.V201, "AFRRSignal", false}, // 2.1 only
		{ocppj.V21, "AFRRSignal", true},
		{ocppj.V201, "Invented", false},
		{"9.9", "Heartbeat", false},
	}
	for _, c := range cases {
		if got := Known(c.v, c.action); got != c.want {
			t.Errorf("Known(%q, %q) = %v, want %v", c.v, c.action, got, c.want)
		}
	}
}
