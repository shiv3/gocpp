package config

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/shiv3/gocpp/cmd/gocpp-csms/internal/txn"
)

func parse(t *testing.T, env map[string]string, args ...string) (*Config, error) {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	b := NewBinder(fs, func(k string) string { return env[k] })
	c := Bind(b)
	if err := b.Err(); err != nil {
		return nil, err
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return c, c.Validate()
}

func TestDefaultsEnvAndFlags(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.OCPPAddr != ":8080" || c.ControlAddr != "127.0.0.1:8081" || c.PathPrefix != "/ocpp/" || len(c.Versions) != 3 || c.Schema != "strict" || c.BootInterval != 300 {
		t.Fatalf("defaults %+v", c)
	}
	c, err = parse(t, map[string]string{
		"GOCPP_CSMS_OCPP_ADDR":     ":9000",
		"GOCPP_CSMS_VERSIONS":      "1.6",
		"GOCPP_CSMS_RECORD":        "true",
		"GOCPP_CSMS_DRAIN_TIMEOUT": "2s",
	}, "--versions", "2.0.1,1.6")
	if err != nil {
		t.Fatal(err)
	}
	if c.OCPPAddr != ":9000" || !c.Record || c.DrainTimeout != 2*time.Second {
		t.Fatalf("env %+v", c)
	}
	if got := c.Subprotocols(); len(got) != 2 || got[0] != "ocpp2.0.1" || got[1] != "ocpp1.6" {
		t.Fatalf("flag beats env: %v", got)
	}
}

func TestInvalid(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		args []string
	}{
		{map[string]string{"GOCPP_CSMS_MAX_CONNECTIONS": "many"}, nil},
		{nil, []string{"--versions", "1.5"}},
		{nil, []string{"--tls-cert", "a.pem"}},
		{nil, []string{"--mtls-match-cpid"}},
		{nil, []string{"--log-format", "xml"}},
		{nil, []string{"--schema", "loose"}},
		{nil, []string{"--path-prefix", "ocpp"}},
	} {
		if _, err := parse(t, tc.env, tc.args...); err == nil {
			t.Errorf("%v %v: no error", tc.env, tc.args)
		}
	}
}

func TestIDTokenStatuses(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil || len(c.IDTokenStatuses) != 0 {
		t.Fatalf("default: %v %v", c.IDTokenStatuses, err)
	}
	c, err = parse(t, nil, "--id-token-statuses", "TAG-INV=Invalid, tag-exp=Expired,A=B=Blocked,X=NoCredit")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"tag-inv": "Invalid", "tag-exp": "Expired", "a=b": "Blocked", "x": "NoCredit"}
	if len(c.IDTokenStatuses) != len(want) {
		t.Fatalf("got %v", c.IDTokenStatuses)
	}
	for k, v := range want {
		if c.IDTokenStatuses[k] != v {
			t.Errorf("%s = %q, want %q (%v)", k, c.IDTokenStatuses[k], v, c.IDTokenStatuses)
		}
	}
	c, err = parse(t, map[string]string{"GOCPP_CSMS_ID_TOKEN_STATUSES": "T=Blocked"})
	if err != nil || c.IDTokenStatuses["t"] != "Blocked" {
		t.Fatalf("env: %v %v", c, err)
	}
	for _, bad := range []string{"T", "=Invalid", "T=", "T=Bogus", "T=accepted", "T=Invalid,", ",T=Invalid", "T=Invalid,t=Blocked", "T=Invalid,,U=Blocked"} {
		if _, err := parse(t, nil, "--id-token-statuses", bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if _, err := parse(t, map[string]string{"GOCPP_CSMS_ID_TOKEN_STATUSES": "T=Bogus"}); err == nil {
		t.Error("bad env value accepted")
	}
}

func TestIDTokenGroups(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil || len(c.IDTokenGroups) != 0 {
		t.Fatalf("default: %v %v", c.IDTokenGroups, err)
	}
	c, err = parse(t, nil, "--id-token-groups", "TAG-A=Family, tag-b=Family,X=Y=G1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"tag-a": "Family", "tag-b": "Family", "x=y": "G1"}
	if len(c.IDTokenGroups) != len(want) {
		t.Fatalf("got %v", c.IDTokenGroups)
	}
	for k, v := range want {
		if c.IDTokenGroups[k] != v {
			t.Errorf("%s = %q, want %q", k, c.IDTokenGroups[k], v)
		}
	}
	c, err = parse(t, map[string]string{"GOCPP_CSMS_ID_TOKEN_GROUPS": "T=G"})
	if err != nil || c.IDTokenGroups["t"] != "G" {
		t.Fatalf("env: %v %v", c, err)
	}
	long := strings.Repeat("g", 37)
	for _, bad := range []string{"T", "=G", "T=", "T=" + long, "T=G,", "T=G,t=H", "T=G,,U=H"} {
		if _, err := parse(t, nil, "--id-token-groups", bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if _, err := parse(t, nil, "--id-token-groups", "T="+strings.Repeat("g", 36)); err != nil {
		t.Errorf("36 characters: %v", err)
	}
}

func TestMaxActiveTransactions(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxActiveTransactions != txn.DefaultMaxActive {
		t.Fatalf("default %d", c.MaxActiveTransactions)
	}
	c, err = parse(t, map[string]string{"GOCPP_CSMS_MAX_ACTIVE_TRANSACTIONS": "0"})
	if err != nil || c.MaxActiveTransactions != 0 {
		t.Fatalf("env: %v %d", err, c.MaxActiveTransactions)
	}
	if _, err := parse(t, nil, "--max-active-transactions", "-1"); err == nil {
		t.Fatal("negative accepted")
	}
}

func TestIDTokenEVSEs(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil || len(c.IDTokenEVSEs) != 0 {
		t.Fatalf("default: %v %v", c.IDTokenEVSEs, err)
	}
	c, err = parse(t, nil, "--id-token-evses", "TAG-E1=1, tag-e12=2+1,TAG-NONE=none")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(c.IDTokenEVSEs); got != "map[tag-e1:[1] tag-e12:[2 1] tag-none:[]]" {
		t.Fatalf("got %s", got)
	}
	c, err = parse(t, map[string]string{"GOCPP_CSMS_ID_TOKEN_EVSES": "T=3"})
	if err != nil || fmt.Sprint(c.IDTokenEVSEs["t"]) != "[3]" {
		t.Fatalf("env: %v %v", c, err)
	}
	for _, bad := range []string{"T", "=1", "T=", "T=0", "T=-1", "T=a", "T=1+", "T=1+1", "T=None", "T=1,", "T=1,t=2", "T=1,,U=2"} {
		if _, err := parse(t, nil, "--id-token-evses", bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestDataTransferVendors(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil || len(c.DataTransferVendors) != 0 {
		t.Fatalf("default: %v %v", c.DataTransferVendors, err)
	}
	c, err = parse(t, nil, "--data-transfer-vendors", "com.example, org.Acme=Ping+status ")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(c.DataTransferVendors); got != "map[com.example:[] org.Acme:[Ping status]]" {
		t.Fatalf("got %s", got)
	}
	c, err = parse(t, map[string]string{"GOCPP_CSMS_DATA_TRANSFER_VENDORS": "v=m"})
	if err != nil || fmt.Sprint(c.DataTransferVendors) != "map[v:[m]]" {
		t.Fatalf("env: %v %v", c, err)
	}
	for _, bad := range []string{"=m", "v=", "v=m+", "v,", ",v", "v,V", "v=m+M", strings.Repeat("v", 256), "v=" + strings.Repeat("m", 51)} {
		if _, err := parse(t, nil, "--data-transfer-vendors", bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestTariffPerKWh(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil || c.TariffPerKWh != nil {
		t.Fatalf("default: %v %v", c.TariffPerKWh, err)
	}
	for _, tc := range []struct {
		in   string
		want float64
	}{{"0", 0}, {"0.25", 0.25}, {" 3 ", 3}} {
		c, err = parse(t, nil, "--tariff-per-kwh", tc.in)
		if err != nil || c.TariffPerKWh == nil || *c.TariffPerKWh != tc.want {
			t.Errorf("%q: %v %v", tc.in, c, err)
		}
	}
	c, err = parse(t, map[string]string{"GOCPP_CSMS_TARIFF_PER_KWH": "0.5"})
	if err != nil || c.TariffPerKWh == nil || *c.TariffPerKWh != 0.5 {
		t.Fatalf("env: %v %v", c, err)
	}
	for _, bad := range []string{"-1", "free", "NaN", "Inf", "1e400"} {
		if _, err := parse(t, nil, "--tariff-per-kwh", bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestBootStatuses(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil || len(c.BootStatuses) != 0 {
		t.Fatalf("default: %v %v", c.BootStatuses, err)
	}
	c, err = parse(t, nil, "--boot-statuses", "CP1=Pending:1, cp2=Rejected,A=B=Pending")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]BootStatus{"CP1": {"Pending", 1}, "cp2": {"Rejected", 0}, "A=B": {"Pending", 0}}
	if len(c.BootStatuses) != len(want) {
		t.Fatalf("got %v", c.BootStatuses)
	}
	for k, v := range want {
		if c.BootStatuses[k] != v {
			t.Errorf("%s = %v, want %v", k, c.BootStatuses[k], v)
		}
	}
	c, err = parse(t, map[string]string{"GOCPP_CSMS_BOOT_STATUSES": "X=Rejected:2"})
	if err != nil || c.BootStatuses["X"] != (BootStatus{"Rejected", 2}) {
		t.Fatalf("env: %v %v", c, err)
	}
	for _, bad := range []string{"CP", "=Pending", "CP=", "CP=Accepted", "CP=pending", "CP=Pending:0", "CP=Pending:x", "CP=Pending:", "CP=Pending,", "CP=Pending,CP=Rejected", "CP=Pending,,D=Rejected"} {
		if _, err := parse(t, nil, "--boot-statuses", bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
