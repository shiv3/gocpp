package config

import (
	"flag"
	"io"
	"testing"
	"time"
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

func TestTariffPerKWh(t *testing.T) {
	c, err := parse(t, nil)
	if err != nil || c.TariffPerKWh != nil {
		t.Fatalf("default: %v %v", c.TariffPerKWh, err)
	}
	for in, want := range map[string]float64{"0": 0, "0.25": 0.25, " 3 ": 3} {
		c, err = parse(t, nil, "--tariff-per-kwh", in)
		if err != nil || c.TariffPerKWh == nil || *c.TariffPerKWh != want {
			t.Errorf("%q: %v %v", in, c, err)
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
